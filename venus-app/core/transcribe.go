package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

// The recognizer sees one completed utterance. It knows nothing about wake models.
type transcriber func(context.Context, []byte) (string, error)

func localWhisper(model string) transcriber { return whisperWith(model, nil) }

// whisperWith adds flags that can depend on the recording.
func whisperWith(model string, extra func(pcm []byte) []string) transcriber {
	if model == "" {
		return nil
	}
	path, err := exec.LookPath("whisper-cli")
	info, statErr := os.Stat(model)
	if err != nil || statErr != nil || !info.Mode().IsRegular() {
		return nil // Never advertise recognition if the local installation is missing.
	}
	path = behindShim(path)
	return func(ctx context.Context, pcm []byte) (string, error) {
		audio := wave(pcm)
		decode := func(flags ...string) ([]byte, error) {
			// An unused output base keeps stdin ("-") from suppressing stdout
			// in whisper.cpp 1.9. No file output format is selected.
			args := []string{"-m", model, "-l", "en", "-np", "-nt", "-of", os.DevNull, "-f", "-"}
			if extra != nil {
				args = append(args, extra(pcm)...)
			}
			cmd := exec.CommandContext(ctx, path, append(args, flags...)...)
			cmd.Stdin = bytes.NewReader(audio)
			var out bytes.Buffer
			cmd.Stdout = &out
			if err := cmd.Start(); err != nil {
				return nil, err
			}
			fullSpeed(cmd.Process)
			err := cmd.Wait()
			return out.Bytes(), err
		}
		// Allow Mac acceleration. A failed local launch can fall back to CPU
		// within the same deadline, without reopening the mic or resending audio.
		var out []byte
		var err error
		if runtime.GOOS == "darwin" {
			out, err = decode()
		}
		if runtime.GOOS != "darwin" || (err != nil && ctx.Err() == nil) {
			out, err = decode("-ng")
		}
		return strings.Join(strings.Fields(string(out)), " "), err
	}
}

// behindShim finds the program that one of Scoop's launchers starts. fullSpeed
// and cancelling only reach the process that Core started itself.
func behindShim(path string) string {
	text, err := os.ReadFile(strings.TrimSuffix(path, filepath.Ext(path)) + ".shim")
	if err != nil {
		return path
	}
	for _, line := range strings.Split(string(text), "\n") {
		if name, value, ok := strings.Cut(line, "="); ok && strings.TrimSpace(name) == "path" {
			if real := strings.Trim(strings.TrimSpace(value), `"`); fileThere(real) {
				return real
			}
		}
	}
	return path
}

// whisper-cli accepts a WAV stream on stdin. Voice v1 always sends 16 kHz mono S16_LE.
func wave(pcm []byte) []byte {
	buf := make([]byte, 44+len(pcm))
	copy(buf, "RIFF")
	binary.LittleEndian.PutUint32(buf[4:], uint32(36+len(pcm)))
	copy(buf[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(buf[16:], 16)
	binary.LittleEndian.PutUint16(buf[20:], 1) // linear PCM
	binary.LittleEndian.PutUint16(buf[22:], 1) // mono
	binary.LittleEndian.PutUint32(buf[24:], 16000)
	binary.LittleEndian.PutUint32(buf[28:], 32000)
	binary.LittleEndian.PutUint16(buf[32:], 2)
	binary.LittleEndian.PutUint16(buf[34:], 16)
	copy(buf[36:], "data")
	binary.LittleEndian.PutUint32(buf[40:], uint32(len(pcm)))
	copy(buf[44:], pcm)
	return buf
}

func (p *voicePeer) transcript(ctx context.Context, recognize transcriber) map[string]any {
	text, err := recognize(ctx, p.pcm)
	if err != nil || ctx.Err() != nil || text == "" || len(text) > 1024 {
		reply := p.finish("cancel")
		switch {
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			reply["reason"] = "timeout"
		case text == "" && err == nil:
			reply["reason"] = "no_speech"
		default:
			reply["reason"] = "recognition_failed"
		}
		return reply
	}
	reply := p.finish("done")
	reply["transcript"] = text
	return reply
}

// One manual turn per connection. Keep reading while Whisper runs so mute,
// cancellation or disconnect stops the child process. Only the worker writes.
func (p *voicePeer) recognizeOnce(c *websocket.Conn, recognize transcriber) {
	c.SetPingHandler(nil)
	c.SetReadDeadline(time.Now().Add(30 * time.Second))
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		reply := p.transcript(ctx, recognize)
		if !errors.Is(ctx.Err(), context.Canceled) {
			c.SetWriteDeadline(time.Now().Add(time.Second))
			c.WriteJSON(reply)
		}
	}()
	// No further application messages are valid during recognition.
	c.ReadMessage()
	cancel()
	<-finished
}
