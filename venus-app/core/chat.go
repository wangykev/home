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

const speechBatch = 3200             // 100 ms, under Voice's 4096-byte message limit.
const maxSpeech = 4 * 60 * 16000 * 2 // Four minutes, longer than any allowed answer.

// speak sends one answer's audio, then tts_end, even after a failure.
func speak(ctx context.Context, c *websocket.Conn, voice speechSynthesizer, id, text string) error {
	end := map[string]string{"type": "tts_end", "session_id": id}
	send := func(kind int, data []byte) error {
		c.SetWriteDeadline(time.Now().Add(3 * time.Second))
		return c.WriteMessage(kind, data)
	}
	audio, err := voice.Synthesize(ctx, text)
	if err == nil {
		defer audio.Close()
		batch := make([]byte, speechBatch)
		for total := 0; err == nil && total < maxSpeech; {
			var n int
			n, err = io.ReadFull(audio, batch)
			n -= n % 2
			total += n
			if n > 0 {
				if e := send(websocket.BinaryMessage, batch[:n]); e != nil {
					return e
				}
			}
		}
	}
	if ctx.Err() != nil {
		end["reason"] = "stopped"
	} else if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		end["reason"] = err.Error()
	}
	data, err := json.Marshal(end)
	if err != nil {
		return err
	}
	return send(websocket.TextMessage, data)
}

// voice is nil when Core has no speech provider. Voice must also ask for speech.
func chatHandler(token string, respond responder, voice speechSynthesizer) http.HandlerFunc {
	return voiceSocket(token, func(c *websocket.Conn) {
		c.SetReadDeadline(time.Now().Add(3 * time.Second))
		var hello struct {
			Type         string
			Version      int
			Capabilities []string
		}
		if c.ReadJSON(&hello) != nil || hello.Type != "hello" || hello.Version != 1 ||
			len(hello.Capabilities) == 0 || len(hello.Capabilities) > 2 || hello.Capabilities[0] != "text" ||
			(len(hello.Capabilities) == 2 && hello.Capabilities[1] != "tts") {
			return
		}
		capabilities := []string{"text"}
		if len(hello.Capabilities) == 1 {
			voice = nil
		} else if voice != nil {
			capabilities = append(capabilities, "tts")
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
		if c.WriteJSON(map[string]any{"type": "ready", "version": 1, "capabilities": capabilities}) != nil {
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
		var early *chatEvent // Arrived during speech and stopped it.
		for {
			var m chatEvent
			if early != nil {
				m, early = *early, nil
			} else {
				select {
				case <-ctx.Done():
					return
				case m = <-events:
				}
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
			reply := make(map[string]any)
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
				if voice != nil {
					reply["speech"] = true
				}
			}
			c.SetWriteDeadline(time.Now().Add(time.Second))
			if c.WriteJSON(reply) != nil {
				return
			}
			if reply["speech"] == nil {
				continue
			}
			// The text is already with Voice, so a speech problem never loses an answer.
			speech, stop := context.WithCancel(ctx)
			sent := make(chan error, 1)
			go func() { sent <- speak(speech, c, voice, m.ID, answer) }()
			select {
			case err = <-sent:
			case next := <-events:
				early = &next
				stop()
				err = <-sent
			}
			stop()
			if err != nil {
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
	var voice speechSynthesizer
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
		output := "terminal replies"
		if voice = speechFromEnv(); voice != nil {
			output = "answers go to ElevenLabs to be spoken"
		}
		fmt.Println("Gemini 3.5 Flash-Lite | active transcripts and recent turns go to Google | " + output)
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
	mux.HandleFunc("GET /ws/voice", chatHandler(token, respond, voice))
	server := http.Server{Handler: mux, ReadHeaderTimeout: 3 * time.Second}
	defer server.Close()
	go server.Serve(l)
	child := exec.Command(".venv/bin/python", append([]string{"-B", script}, args...)...)
	os.Unsetenv("GEMINI_API_KEY")
	os.Unsetenv("GOOGLE_API_KEY")
	os.Unsetenv("VENUS_ELEVENLABS_KEY_FILE")
	os.Unsetenv("VENUS_ELEVENLABS_BACKUP_KEY_FILE")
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
