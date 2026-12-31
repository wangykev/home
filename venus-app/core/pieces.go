package main

import (
	"context"
	"encoding/binary"
	"io"
	"strings"
	"time"
	"unicode"
)

// Pocket TTS reads all of a text before its first sound, so a short first piece
// starts sooner. The rest is made while that plays. Every piece also begins and
// ends with up to 0.7 seconds of silence, which is cut.
const (
	firstWords  = 5 // Fewer could end before the next piece is ready.
	quietLevel  = 200
	breathLevel = 500 // Before the first word. Faint breaths are cut too.
	quietBlock  = 160 // 10 ms at 16 kHz.
	leadKept    = 3   // Blocks before the first sound, for soft consonants.
	commaPause  = 120 * time.Millisecond
	periodPause = 350 * time.Millisecond
)

var shortForms = set("mr", "mrs", "ms", "dr", "st", "vs", "etc", "no", "jr", "sr", "prof", "approx", "am", "pm", "us", "uk", "eg", "ie")

// breaks reports where text could pause: after a comma or similar, or at the
// end of a sentence.
func breaks(word, next string) (comma, sentence bool) {
	bare := strings.TrimRight(word, `"”’')`)
	if bare == "" || next == "" {
		return false, false
	}
	start := []rune(strings.TrimLeft(next, `"“‘'(`))
	switch bare[len(bare)-1] {
	case ',', ';', ':':
		// "December 31, 2026" and "at 7, 8 and 9" belong together.
		return len(start) > 0 && !unicode.IsDigit(start[0]), false
	case '!', '?':
		return false, true
	case '.':
		name := strings.ToLower(strings.ReplaceAll(bare, ".", ""))
		return false, len(start) > 0 && !unicode.IsLower(start[0]) && !shortForms[name] && len([]rune(name)) > 1
	}
	return false, false
}

// pieces splits an answer into its first phrase, the rest of that sentence and
// everything else. Short leftovers join their neighbor.
func pieces(text string) []string {
	words := strings.Fields(text)
	var out []string
	from := 0
	for i := 0; i < len(words)-1 && len(out) < 2; i++ {
		comma, sentence := breaks(words[i], words[i+1])
		if i+1-from >= firstWords && len(words)-i-1 >= firstWords && (sentence || comma && len(out) == 0) {
			out = append(out, strings.Join(words[from:i+1], " "))
			from = i + 1
		}
	}
	return append(out, strings.Join(words[from:], " "))
}

// joined plays pieces one after another. Each is requested once the last has
// been made, which is well before it has been heard.
type joined struct {
	ctx  context.Context
	open func(ctx context.Context, text string) (io.ReadCloser, error)
	now  io.ReadCloser
	rest []string
}

func (j *joined) Close() error { return j.now.Close() }

func (j *joined) Read(p []byte) (int, error) {
	for {
		n, err := j.now.Read(p)
		if n > 0 || err != io.EOF || len(j.rest) == 0 {
			return n, err
		}
		j.now.Close()
		next, err := j.open(j.ctx, j.rest[0])
		if err != nil {
			j.rest = nil
			return 0, err
		}
		j.now, j.rest = next, j.rest[1:]
	}
}

// pauseAfter is how much silence to leave at the end of a piece.
func pauseAfter(text string) time.Duration {
	if strings.HasSuffix(text, ",") || strings.HasSuffix(text, ";") || strings.HasSuffix(text, ":") {
		return commaPause
	}
	return periodPause
}

// trimmed cuts the silence before the first sound of 16 kHz PCM, and what is
// longer than pause after the last. Silence in between stays.
type trimmed struct {
	io.ReadCloser
	pause   int // Blocks.
	block   []byte
	started bool
	quiet   int    // Blocks since the last sound.
	held    []byte // Silence that is cut unless more sound follows.
	out     []byte
	err     error
}

func trim(from io.ReadCloser, pause time.Duration) *trimmed {
	return &trimmed{ReadCloser: from, pause: int(pause / (10 * time.Millisecond)), block: make([]byte, 2*quietBlock)}
}

func (t *trimmed) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for len(t.out) == 0 {
		if t.err != nil {
			return 0, t.err
		}
		n, err := io.ReadFull(t.ReadCloser, t.block)
		if err == io.ErrUnexpectedEOF {
			err = io.EOF
		}
		t.err = err
		t.take(t.block[:n-n%2])
	}
	n := copy(p, t.out)
	t.out = t.out[n:]
	return n, nil
}

func (t *trimmed) take(block []byte) {
	loud, level := false, quietLevel
	if !t.started {
		level = breathLevel
	}
	for i := 0; i < len(block); i += 2 {
		v := int(int16(binary.LittleEndian.Uint16(block[i:])))
		loud = loud || v > level || v < -level
	}
	switch {
	case loud:
		t.out = append(append(t.out[:0:0], t.held...), block...)
		t.held, t.quiet, t.started = nil, 0, true
	case !t.started:
		t.held = append(t.held, block...)
		t.held = t.held[max(0, len(t.held)-leadKept*2*quietBlock):]
	case t.quiet < t.pause:
		// Passed on at once, so the speaker never waits for it.
		t.quiet++
		t.out = append(t.out[:0:0], block...)
	default:
		t.held = append(t.held, block...)
	}
}
