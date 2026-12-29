package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"
	"unicode"

	"github.com/gorilla/websocket"
)

type chatEvent struct {
	Type   string `json:"type"`
	ID     string `json:"session_id"`
	Reason string `json:"reason"`
	Text   string `json:"text"`
}

func chatHandler(token string, respond responder) http.HandlerFunc {
	return voiceSocket(token, func(c *websocket.Conn) {
		c.SetReadDeadline(time.Now().Add(3 * time.Second))
		var hello struct {
			Type         string
			Version      int
			Capabilities []string
		}
		if c.ReadJSON(&hello) != nil || hello.Type != "hello" || hello.Version != 1 ||
			len(hello.Capabilities) != 1 || hello.Capabilities[0] != "text" {
			return
		}
		// The three-second deadline protects hello only. A foreground trial
		// can wait for a wake for its entire duration. Voice pings every 3s.
		refresh := func() error { return c.SetReadDeadline(time.Now().Add(12 * time.Second)) }
		if refresh() != nil {
			return
		}
		pong := c.PingHandler()
		c.SetPingHandler(func(data string) error {
			if err := refresh(); err != nil {
				return err
			}
			return pong(data)
		})
		c.SetWriteDeadline(time.Now().Add(time.Second))
		if c.WriteJSON(map[string]any{"type": "ready", "version": 1, "capabilities": hello.Capabilities}) != nil {
			return
		}

		// A single read loop detects disconnects even while an HTTP call is in flight.
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		events := make(chan chatEvent, 1)
		go func() {
			defer cancel()
			for {
				kind, data, err := c.ReadMessage()
				var m chatEvent
				if err != nil || kind != websocket.TextMessage || json.Unmarshal(data, &m) != nil {
					return
				}
				select {
				case events <- m:
					if refresh() != nil {
						return
					}
				case <-ctx.Done():
					return
				}
			}
		}()
		d := dialogue{respond: respond}
		last := ""
		for {
			var m chatEvent
			select {
			case <-ctx.Done():
				return
			case m = <-events:
			}
			if m.Type == "reset" {
				d.history = nil
				continue
			}
			if m.Type != "ask" || !turnPattern.MatchString(m.ID) || m.ID == last ||
				(m.Reason != "wake_word" && m.Reason != "follow_up") {
				return
			}
			last = m.ID
			reply := make(map[string]string)
			reply["session_id"] = m.ID
			answer, err := d.ask(ctx, m.Text, m.Reason == "follow_up")
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				d.history = nil
				reply["type"] = "cancel"
				reply["reason"] = err.Error()
			} else {
				reply["type"] = "done"
				reply["answer"] = answer
			}
			c.SetWriteDeadline(time.Now().Add(time.Second))
			if c.WriteJSON(reply) != nil {
				return
			}
		}
	})
}

// Only the offline synthetic check selects this function.
func demoReply(_ context.Context, turns []message) (string, error) {
	switch len(turns) {
	case 1:
		return "Offline demo. Paris.", nil
	case 3:
		return "Offline follow-up with context. The Seine.", nil
	}
	return "", invalidVoice
}

func chatTrial(mode string, args []string) error {
	var respond responder
	script := "voice/session.py"
	if mode == "--check-chat" {
		respond = demoReply
		script = "voice/check_handsfree.py"
		args = []string{"--chat"}
		fmt.Println("Offline conversation check | synthetic only")
	} else {
		// The foreground wrapper supplies a private pipe. Close it before Voice starts.
		secret := os.NewFile(3, "gemini key")
		if secret == nil {
			return errors.New("start with bash voice/chat.sh")
		}
		key, err := bufio.NewReaderSize(secret, 256).ReadSlice('\n')
		secret.Close()
		if err != nil || len(key) < 2 || strings.ContainsAny(string(key[:len(key)-1]), " \t\r") {
			return errors.New("enter the Gemini API key at the prompt")
		}
		respond = gemini(string(key[:len(key)-1]))
		if len(args) == 1 && args[0] == "--text" {
			return typedChat(respond, os.Stdin, os.Stdout)
		}
		fmt.Println("Gemini 3.5 Flash-Lite | active transcripts and recent turns go to Google | terminal replies")
		args = append([]string{"--gemini"}, args...)
	}

	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer l.Close()
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return err
	}
	token := hex.EncodeToString(secret[:])
	mux := http.NewServeMux()
	mux.HandleFunc("GET /ws/voice", chatHandler(token, respond))
	server := http.Server{Handler: mux, ReadHeaderTimeout: 3 * time.Second}
	defer server.Close()
	go server.Serve(l)
	child := exec.Command(".venv/bin/python", append([]string{"-B", script}, args...)...)
	os.Unsetenv("GEMINI_API_KEY")
	os.Unsetenv("GOOGLE_API_KEY")
	child.Env = append(os.Environ(), "VENUS_VOICE_TOKEN="+token, "VENUS_CORE_WS=ws://"+l.Addr().String()+"/ws/voice")
	child.Stdin, child.Stdout, child.Stderr = os.Stdin, os.Stdout, os.Stderr
	return child.Run()
}

func typedChat(respond responder, input io.Reader, output io.Writer) error {
	fmt.Fprintln(output, "Gemini 3.5 Flash-Lite | typed test | mic off | /reset clears history | /quit exits")
	d := dialogue{respond: respond}
	scanner := bufio.NewScanner(input)
	for {
		fmt.Fprint(output, "You › ")
		if !scanner.Scan() {
			return scanner.Err()
		}
		if strings.IndexFunc(scanner.Text(), unicode.IsControl) >= 0 {
			fmt.Fprintln(output, "Skipped terminal control input. Type a question or /quit.")
			continue
		}
		line := strings.TrimSpace(scanner.Text())
		switch line {
		case "/quit":
			return nil
		case "/reset":
			d.history = nil
			continue
		case "":
			continue
		}
		answer, err := d.ask(context.Background(), line, len(d.history) > 0)
		if err != nil {
			fmt.Fprintln(output, "Venus ›", err)
			continue
		}
		fmt.Fprintln(output, "Venus ›", answer)
	}
}
