// Package opencode sends requests to an OpenCode server.
package opencode

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
)

type Server struct{ URL, Password string }

// Do sends one request. The answer can be that the server refused it.
func (s Server) Do(ctx context.Context, method, path string, body []byte) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, method, s.URL+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.SetBasicAuth("opencode", s.Password)
	return http.DefaultClient.Do(request)
}

// Get decodes the data that the server answers with.
func (s Server) Get(ctx context.Context, path string, data any) error {
	response, err := s.Do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("opencode answered %s with %s", path, response.Status)
	}
	return json.NewDecoder(response.Body).Decode(&struct{ Data any }{data})
}
