// Compacts the running Claude Code session when message.CompactIdle asks for it
// with a file. A request through the inbox would reach the model wherever this
// plugin does not run.
import type { EngineInterface, Register } from 'claude-code'

type Answer = { outcome: string; reason: string }

// compact settles nothing when /clear or /resume put another conversation in
// this process: nobody asked for its summary.
async function compact($: EngineInterface, session: string): Promise<Answer | undefined> {
  const { state } = await $.session.info()
  // Nothing may be awaited between this and the compaction.
  if ((await $.session.id()) !== session) return
  if (state?.status !== 'idle') {
    const doing = state?.waitingFor ? `waiting: ${state.waitingFor}` : state?.status ?? 'in an unknown state'
    return { outcome: 'refused', reason: `Claude Code is ${doing}` }
  }
  try {
    const { skip } = await $.session.compact()
    if (skip !== undefined) return { outcome: 'cancelled', reason: skip }
    return { outcome: 'completed', reason: 'Claude Code compacted the session' }
  } catch (error) {
    const reason = error instanceof Error ? error.message : String(error)
    const outcome = reason.includes('compacts between turns') ? 'refused'
      : /(Not enough|No) messages to compact/.test(reason) ? 'nothing_to_compact' : 'failed'
    return { outcome, reason }
  }
}

async function settle($: EngineInterface, session: string, id: string) {
  const answer = await compact($, session)
  // The answer belongs in the transcript of the session that was asked.
  if (!answer || (await $.session.id()) !== session) return
  // The model never reads a system row, and one without text is not drawn.
  await $.session.append({ message: { type: 'system', name: 'agent-protocol-kit.compacted', content: [], data: { id, ...answer } } })
}

// A request is <session>.<id>.json. Whoever removes the file has it: this
// process, another one with the session open, or CompactIdle taking it back.
async function take($: EngineInterface, session: string, id: string, path: string) {
  const { until } = JSON.parse(await $.fs.read(path))
  if ((await $.clock.now()) > until) return // CompactIdle takes it back
  await $.fs.remove(path)
  await settle($, session, id)
}

async function look($: EngineInterface) {
  const root = (await $.env.get('CLAUDE_CONFIG_DIR')) || `${await $.env.get('HOME')}/.claude`
  const directory = `${root}/apk/compact`
  const session = await $.session.id()
  for (const { name } of await $.fs.list(directory).catch(() => [])) {
    if (!name.startsWith(`${session}.`) || !name.endsWith('.json')) continue
    await take($, session, name.slice(session.length + 1, -'.json'.length), `${directory}/${name}`)
      .catch(error => $.ui.log(`agent-protocol-kit: ${name}: ${error}`, { to: 'debug' }))
  }
}

export const register: Register = on => {
  on('session.start', async ($, e, next) => {
    if (e.isInteractive) $.clock.every(500, () => look($))
    return next(e)
  })
}
