package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"time"
)

// fishVoice is Fish Audio's older free model. On 2027-01-01 it started in about
// 0.3 seconds over an open connection. The newer free one took over 35. Fish
// calls it deprecated, so it needs a backup.
type fishVoice struct {
	url, key, voice string
	style           string // Said to the model, not aloud.
	client          *http.Client
	used            atomic.Int64 // When the connection was last opened or used, in Unix ms.
}

const (
	fishURL   = "https://api.fish.audio"
	fishModel = "s2.1-pro-free" // Fish bills a misspelled model as its paid one.
	fishFresh = 20 * time.Second
	fishStall = 5 * time.Second // Without sound, it isn't coming.
)

var (
	fishFailed  = errors.New("Fish Audio unavailable")
	fishRefused = errors.New("Fish Audio refused the key, voice or model")
	fishLimit   = errors.New("Fish Audio's free limit was reached")
)

func newFish(key, voice, style string) *fishVoice {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.ResponseHeaderTimeout = fishStall
	return &fishVoice{url: fishURL, key: key, voice: voice, style: style, client: &http.Client{Transport: t}}
}

// prepare opens the connection, which takes 0.1 to 0.5 seconds. It sends nothing.
func (f *fishVoice) prepare() {
	now, last := time.Now().UnixMilli(), f.used.Load()
	if now-last < fishFresh.Milliseconds() || !f.used.CompareAndSwap(last, now) {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), fishStall)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.url+"/", nil)
		if err != nil {
			return
		}
		res, err := f.client.Do(req)
		if err != nil {
			f.used.Store(0)
			return
		}
		io.Copy(io.Discard, io.LimitReader(res.Body, 1<<16))
		res.Body.Close()
	}()
}

// Brackets and tags are directions to the model, so an answer can't have them.
var fishPlain = strings.NewReplacer("[", "(", "]", ")", "<", " ", ">", " ")

func (f *fishVoice) Synthesize(ctx context.Context, text string) (io.ReadCloser, error) {
	body, err := json.Marshal(map[string]any{"text": f.style + fishPlain.Replace(text), "reference_id": f.voice,
		"format": "pcm", "sample_rate": 16000, "latency": "low"})
	if err != nil {
		return nil, err
	}
	asked := ctx
	ctx, cancel := context.WithCancel(ctx)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.url+"/v1/tts", bytes.NewReader(body))
	if err != nil {
		cancel()
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+f.key)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("model", fishModel)
	res, err := f.client.Do(req)
	if err != nil {
		cancel()
		if asked.Err() != nil {
			return nil, asked.Err()
		}
		return nil, fishFailed
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		cancel()
		switch res.StatusCode {
		case http.StatusPaymentRequired, http.StatusTooManyRequests:
			return nil, fishLimit
		case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusUnprocessableEntity:
			return nil, fmt.Errorf("%w (%d)", fishRefused, res.StatusCode)
		}
		return nil, fishFailed
	}
	f.used.Store(time.Now().UnixMilli())
	return &fishStream{asked, res.Body, cancel}, nil
}

type fishStream struct {
	ctx    context.Context // Of whoever asked.
	body   io.ReadCloser
	cancel func()
}

func (s *fishStream) Read(p []byte) (int, error) {
	stalled := time.AfterFunc(fishStall, s.cancel)
	defer stalled.Stop()
	n, err := s.body.Read(p)
	switch {
	case err == nil || err == io.EOF:
	case s.ctx.Err() != nil:
		err = s.ctx.Err()
	default:
		err = fishFailed
	}
	return n, err
}

func (s *fishStream) Close() error {
	s.cancel()
	return s.body.Close()
}
