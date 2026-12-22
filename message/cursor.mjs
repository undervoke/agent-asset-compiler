import { randomUUID } from "node:crypto";

// lines holds, per agent, a promise of the run that its last message starts.
// send() rejects a second run, so messages that wait start theirs in turn.
const lines = new WeakMap();

// inject delivers one message to an agent of the Cursor SDK from the process
// that owns it. run is the agent's latest run, or undefined before the first,
// and options are those of agent.send. It throws only before anything is sent.
// It settles once the SDK tells what became of the message, which for one sent
// during a run can take until the run ends. The receipt has the fields of
// message.Receipt; accepted means that the SDK took the message, not that its
// run succeeds. next is the run that the message starts, if it does.
export async function inject(agent, run, message, options) {
  const { id = randomUUID(), kind = "user", text } = message;
  const delivery = message.delivery || "steer";
  if (kind !== "user") {
    throw Object.assign(new Error(`cursor-sdk does not support "${kind}" messages; it supports [user]`), { code: "unsupported_kind", surface: "cursor-sdk", kind, supported: ["user"] });
  }
  if (delivery !== "steer" && delivery !== "queue") throw new Error(`unknown delivery preference "${delivery}"`);
  const receipt = {
    message_id: id, kind, preference: delivery, timing: "next_action", submitted: false, submitted_at: new Date().toISOString(),
    outcome: "unknown", evidence: "", wake: { outcome: "not_attempted" },
  };
  if (run?.status === "running") {
    const steered = run.steer && await steer(run, text, receipt);
    if (steered) return steered;
    receipt.timing = run.steer || delivery === "queue" ? "next_turn" : "interrupt";
    if (receipt.timing === "interrupt") await run.cancel();
  }
  const started = start(agent, run, lines.get(agent), text, receipt, options);
  lines.set(agent, started.then(({ next }) => next, () => undefined));
  return started;
}

// steer returns undefined when the run hands the message back undelivered.
async function steer(run, text, receipt) {
  try {
    const ack = await run.steer(text);
    if (ack === "revert_to_followup") return undefined;
    Object.assign(receipt, { submitted: true, outcome: "accepted", evidence: `run.steer reported ${ack.outcome ?? ack}` });
    if (ack.outcome === "queued") receipt.timing = "next_turn";
    return { receipt, next: ack.run };
  } catch (error) {
    // It may have arrived, so sending it again could deliver it twice.
    Object.assign(receipt, { submitted: true, evidence: `run.steer: ${error.message}` });
    return { receipt };
  }
}

// compact asks an agent of the Cursor SDK to summarize its conversation now,
// from the process that owns it. run is the agent's latest run, or undefined.
// It waits for a running run to end, then settles once the summary run ends.
// The caller reads the session before and after to tell what was stored.
export async function compact(agent, run, { signal } = {}) {
  if (!signal?.aborted && run?.status === "running") await waitUntilIdle(run, signal);
  if (signal?.aborted) return { outcome: "cancelled", reason: "cancelled before the summary run was started" };
  let next;
  try {
    next = await agent.summarize();
  } catch (error) {
    if (error.code === "agent_busy") throw error;
    if (/no saved conversation/.test(String(error?.message ?? error))) {
      return { outcome: "nothing_to_compact", reason: String(error.message) };
    }
    return { outcome: "failed", reason: String(error?.message ?? error) };
  }
  return settleSummary(next, signal);
}

async function waitUntilIdle(run, signal) {
  if (!signal) return run.wait();
  let abort;
  const aborted = new Promise((resolve) => { abort = resolve; });
  signal.addEventListener("abort", abort, { once: true });
  try {
    await Promise.race([run.wait(), aborted]);
  } finally {
    signal.removeEventListener("abort", abort);
  }
}

async function settleSummary(next, signal) {
  let cancelError;
  const abort = () => {
    void Promise.resolve().then(() => next.cancel()).catch((error) => { cancelError = String(error); });
  };
  signal?.addEventListener("abort", abort);
  if (signal?.aborted) abort(); // summarize may have been awaiting its run handle
  try {
    let summary;
    const streaming = (async () => {
      for await (const m of next.stream()) {
        if (m.type === "summary") summary = m;
      }
    })().catch(() => {}); // the run can still settle after a stream error
    const waited = await next.wait();
    await streaming;
    const status = waited?.status ?? next.status;
    const reason = `run ${next.id} ended ${status}`;
    if (status === "cancelled") return { outcome: "cancelled", reason };
    if (summary?.status === "completed") return { outcome: "completed", reason: "the summary run reported completed", fallback: summary.fallback === true };
    if (summary?.status === "error" || status === "error") return { outcome: "failed", reason };
    return { outcome: "unknown", reason: cancelError ? `${reason}; cancel: ${cancelError}` : reason };
  } finally {
    signal?.removeEventListener("abort", abort);
  }
}

// start begins a run with the message once the current run and those of
// earlier messages have ended.
async function start(agent, run, line, text, receipt, options) {
  if (run?.status === "running") await run.wait();
  const earlier = await line;
  if (earlier?.status === "running") {
    receipt.timing = "next_turn";
    await earlier.wait();
  }
  try {
    const next = await agent.send(text, { ...options, idempotencyKey: receipt.message_id });
    Object.assign(receipt, { submitted: true, native_id: next.id, outcome: "accepted", evidence: `agent.send started run ${next.id}`, wake: { outcome: "implicit" } });
    return { receipt, next };
  } catch (error) {
    // A run that the caller started itself keeps send() from sending.
    if (error.code === "agent_busy") throw error;
    Object.assign(receipt, { submitted: true, evidence: `agent.send: ${error.message}` });
    return { receipt };
  }
}
