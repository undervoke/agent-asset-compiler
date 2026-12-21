package model

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"time"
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
	offered, err := openCodeOffer(ctx, server.URL, password)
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
func openCodeOffer(ctx context.Context, url, password string) (offered []openCodeModel, err error) {
	plugins := []struct{}{}
	for began := time.Now(); len(plugins) == 0 && time.Since(began) < 5*time.Second; time.Sleep(25 * time.Millisecond) {
		if err := openCodeData(ctx, url+"/api/plugin", password, &plugins); err != nil {
			return nil, err
		}
	}
	err = openCodeData(ctx, url+"/api/model", password, &offered)
	return offered, err
}

func openCodeData(ctx context.Context, url, password string, data any) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	request.SetBasicAuth("opencode", password)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("opencode answered %s with %s", url, response.Status)
	}
	return json.NewDecoder(response.Body).Decode(&struct{ Data any }{data})
}
