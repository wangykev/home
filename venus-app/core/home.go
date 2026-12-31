package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// homeAssistant calls the four board commands in homeassistant/packages/venus.yaml,
// passes sentences to the built-in assistant and switches lights (devices.go).
// The access key could do more, so nothing here takes a command name from
// outside Core.
type homeAssistant struct {
	base, token string
	client      *http.Client
}

func newHomeAssistant(base, token string) *homeAssistant {
	return &homeAssistant{strings.TrimRight(base, "/"), token, &http.Client{
		Timeout: 8 * time.Second,
		// Never send the key to another address.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func homeFromEnv() *homeAssistant {
	base := os.Getenv("VENUS_HOME_URL")
	token, ok := readSecret("VENUS_HOME_TOKEN_FILE")
	if base == "" || token == "" {
		if ok && (base != "" || token != "") {
			log.Print("Home Assistant is off. Set both VENUS_HOME_URL and VENUS_HOME_TOKEN_FILE.")
		}
		return nil
	}
	if u, err := url.Parse(base); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || strings.ContainsAny(token, " \t") {
		log.Print("Home Assistant is off. Check VENUS_HOME_URL and the access key file.")
		return nil
	}
	return newHomeAssistant(base, token)
}

func (h *homeAssistant) call(ctx context.Context, command string, data any, into any) error {
	body, err := json.Marshal(data)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		h.base+"/api/services/rest_command/"+command+"?return_response", bytes.NewReader(body))
	if err != nil {
		return homeDown
	}
	req.Header.Set("Authorization", "Bearer "+h.token)
	req.Header.Set("Content-Type", "application/json")
	res, err := h.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return homeDown
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		return homeDenied
	case http.StatusBadRequest, http.StatusNotFound:
		return homeSetup
	case http.StatusInternalServerError:
		return boardDown // The command ran and got no answer.
	default:
		return homeDown
	}
	var reply struct {
		Response struct {
			Status  int             `json:"status"`
			Content json.RawMessage `json:"content"`
		} `json:"service_response"`
	}
	if json.NewDecoder(io.LimitReader(res.Body, 256<<10)).Decode(&reply) != nil {
		return homeDown
	}
	if reply.Response.Status != http.StatusOK {
		return boardDown
	}
	if into != nil && json.Unmarshal(reply.Response.Content, into) != nil {
		return boardDown
	}
	return nil
}

func (h *homeAssistant) message(ctx context.Context, text string, seconds int) error {
	return h.call(ctx, "venus_board_message", map[string]any{"text": text, "seconds": seconds}, nil)
}

func (h *homeAssistant) app(ctx context.Context, name string) error {
	return h.call(ctx, "venus_board_app", map[string]any{"app": name}, nil)
}

func (h *homeAssistant) stop(ctx context.Context) error {
	return h.call(ctx, "venus_board_stop", map[string]any{}, nil)
}

func (h *homeAssistant) now(ctx context.Context) (boardNow, error) {
	var s struct {
		String    string `json:"string"`
		App       string `json:"active_app"`
		Playlist  string `json:"active_playlist"`
		Transport struct {
			Connected bool `json:"connected"`
		} `json:"transport"`
	}
	if err := h.call(ctx, "venus_board_state", map[string]any{}, &s); err != nil {
		return boardNow{}, err
	}
	if s.App == "" {
		s.App = s.Playlist
	}
	return boardNow{s.String, s.App, s.Transport.Connected}, nil
}
