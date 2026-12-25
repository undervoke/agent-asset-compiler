package model

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"time"

	"github.com/undervoke/agent-protocol-kit/internal/opencode"
)

type openCodeModel struct {
	ID, ProviderID, Name string
	Enabled              bool
	Limit                struct{ Context, Input int }
	Variants             []struct{ ID string }
}

// openCode asks a server of its own on the database of the user, which has the
// sign-ins. The server notes there that the directory was opened. The list can
// lack the models of a catalog that OpenCode has not downloaded yet, as that of
// "opencode models" can.
func openCode(ctx context.Context, q Query) ([]Model, error) {
	password := rand.Text()
	q.Env = append(q.environment(), "OPENCODE_PASSWORD="+password)
	p, err := start(q.command(ctx, "opencode", "serve", "--stdio", "--port", "0"))
	if err != nil {
		return nil, err
	}
	defer p.close()
	var server struct{ URL string }
	line, err := p.stdout.ReadBytes('\n')
	if err != nil {
		return nil, p.failed(err)
	}
	if err := json.Unmarshal(line, &server); err != nil {
		return nil, fmt.Errorf("opencode: %w: %s", err, line)
	}
	offered, err := openCodeOffer(ctx, opencode.Server{URL: server.URL, Password: password})
	var list []Model
	for _, m := range offered {
		if !m.Enabled {
			continue
		}
		one := Model{ID: m.ProviderID + "/" + m.ID, Name: m.Name, ContextWindow: m.Limit.Context, Efforts: []string{}}
		if m.Limit.Input > 0 {
			one.ContextWindow = min(m.Limit.Input, m.Limit.Context)
		}
		for _, variant := range m.Variants {
			one.Efforts = append(one.Efforts, variant.ID)
		}
		list = append(list, one)
	}
	return list, err
}

// openCodeOffer waits for the plugins of OpenCode, which provide the models.
func openCodeOffer(ctx context.Context, server opencode.Server) (offered []openCodeModel, err error) {
	plugins := []struct{}{}
	for began := time.Now(); len(plugins) == 0 && time.Since(began) < 5*time.Second; time.Sleep(25 * time.Millisecond) {
		if err := server.Get(ctx, "/api/plugin", &plugins); err != nil {
			return nil, err
		}
	}
	err = server.Get(ctx, "/api/model", &offered)
	return offered, err
}
