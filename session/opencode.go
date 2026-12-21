package session

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"time"
)

// connectOpenCode asks the background service that owns every session of this
// user. A session of a standalone or remote server is not registered there.
func connectOpenCode(ctx context.Context, h Host, c *Connection) {
	var service struct{ URL, Password, Version string }
	path := filepath.Join(h.dir("XDG_STATE_HOME", ".local/state"), "opencode", "service.json")
	if err := readJSON(path, &service); err != nil {
		c.set(Unknown, "the OpenCode background service is not registered; a standalone server is not discoverable")
		return
	}
	c.Version, c.Route = service.Version, Route{Address: service.URL, Secret: service.Password}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, service.URL+"/api/session/"+c.ID, nil)
	if err != nil {
		c.set(Unknown, err.Error())
		return
	}
	request.SetBasicAuth("opencode", service.Password)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		c.set(Unknown, "the registered OpenCode service does not answer")
		return
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusOK:
		c.set(Connectable, "")
	case http.StatusNotFound:
		c.set(Closed, "the OpenCode service has no such session")
	default:
		var failure struct{ Message string }
		json.NewDecoder(response.Body).Decode(&failure)
		c.set(Unknown, response.Status+" "+failure.Message)
	}
}
