package main

import (
	"context"
	"io"
	"log"
	"time"
)

// jessicaBy is how long the online voice has to be heard before Eve answers.
// Most answers took 0.11 to 0.18 seconds on 2026-12-31.
const jessicaBy = 210 * time.Millisecond

// preparer can get ready for an answer that isn't known yet.
type preparer interface{ prepare() }

func prepare(v speechSynthesizer) {
	if p, ok := v.(preparer); ok {
		p.prepare()
	}
}

// backedSpeech has two voices make every answer. The first one speaks unless it
// fails or isn't heard in time. One voice says the whole answer.
type backedSpeech struct {
	first, backup speechSynthesizer
	by            time.Duration
}

func (b *backedSpeech) prepare() { prepare(b.first) }

// stop ends the backup's server.
func (b *backedSpeech) stop() {
	if s, ok := b.backup.(interface{ stop() }); ok {
		s.stop()
	}
}

// begun is an answer that can be heard, or why it can't.
type begun struct {
	audio  io.ReadCloser
	opened []byte // Already read from audio.
	err    error
	cancel func()
}

func (b *begun) Read(p []byte) (int, error) {
	if len(b.opened) > 0 {
		n := copy(p, b.opened)
		b.opened = b.opened[n:]
		return n, nil
	}
	return b.audio.Read(p)
}

func (b *begun) Close() error {
	defer b.cancel()
	if b.audio == nil {
		return nil
	}
	return b.audio.Close()
}

// begin synthesizes text and waits for its first sound.
func begin(ctx context.Context, v speechSynthesizer, text string) (<-chan *begun, func()) {
	ctx, cancel := context.WithCancel(ctx)
	out := make(chan *begun, 1)
	go func() {
		b := &begun{cancel: cancel}
		if b.audio, b.err = v.Synthesize(ctx, text); b.err == nil {
			block := make([]byte, speechBatch)
			n := 0
			for n == 0 && b.err == nil {
				n, b.err = b.audio.Read(block)
			}
			if b.opened = block[:n]; n > 0 {
				b.err = nil // A later Read reports it again.
			} else if b.err == io.EOF {
				b.err = speechFailed
			}
		}
		out <- b
	}()
	return out, cancel
}

func (b *backedSpeech) Synthesize(ctx context.Context, text string) (io.ReadCloser, error) {
	timer := time.NewTimer(b.by)
	defer timer.Stop()
	firstOut, stopFirst := begin(ctx, trimmedSpeech{b.first}, text)
	backupOut, stopBackup := begin(ctx, b.backup, text)
	var first, backup *begun
	// Stop a voice that isn't needed, without waiting for it.
	drop := func(got *begun, out <-chan *begun, stop func()) {
		stop()
		go func() {
			if got == nil {
				got = <-out
			}
			got.Close()
		}()
	}
	late := false
	for {
		switch {
		case first != nil && first.err == nil:
			drop(backup, backupOut, stopBackup)
			return first, nil
		case backup != nil && backup.err == nil && (late || first != nil):
			if first != nil {
				log.Printf("Voice: %v. The backup voice answered.", first.err)
			} else {
				log.Printf("Voice: nothing from the first voice after %d ms. The backup voice answered.", b.by.Milliseconds())
			}
			drop(first, firstOut, stopFirst)
			return backup, nil
		case first != nil && backup != nil:
			first.Close()
			backup.Close()
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, first.err
		}
		select {
		case first = <-firstOut:
		case backup = <-backupOut:
		case <-timer.C:
			late = true
		case <-ctx.Done():
			drop(first, firstOut, stopFirst)
			drop(backup, backupOut, stopBackup)
			return nil, ctx.Err()
		}
	}
}

// trimmedSpeech skips the silence a voice starts with.
type trimmedSpeech struct{ speechSynthesizer }

func (t trimmedSpeech) Synthesize(ctx context.Context, text string) (io.ReadCloser, error) {
	audio, err := t.speechSynthesizer.Synthesize(ctx, text)
	if err != nil {
		return nil, err
	}
	return trim(audio, periodPause), nil
}
