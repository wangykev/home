package main

import (
	"context"
	"errors"
	"io"
	"log"
	"sync/atomic"
	"time"
)

// jessicaBy is how long the online voice has to be heard before Eve answers.
// On 2027-01-01, answers took 0.13 to 0.16 seconds once connected, and 0.20 to
// 0.27 when typed commands left no time for that. A few took up to 0.71.
const jessicaBy = 500 * time.Millisecond

// goneInRow is how many times in a row ElevenLabs must say the voice is gone
// before only the backup speaks. Slow answers, lost Wi-Fi, a bad key and spent
// credits don't count, because the voice can come back from those.
const goneInRow = 3

// lateReply is how long a slow first voice may still say that it is gone.
const lateReply = time.Second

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

	gone atomic.Int32 // Times in a row that the first voice was gone.
}

func (b *backedSpeech) prepare() {
	if !b.switched() {
		prepare(b.first)
	}
}

// switched reports that the first voice is gone for good, until Core restarts.
func (b *backedSpeech) switched() bool { return b.gone.Load() >= goneInRow }

// note learns from how the first voice did.
func (b *backedSpeech) note(err error) {
	if err == nil {
		b.gone.Store(0)
	} else if errors.Is(err, voiceGone) && b.gone.Add(1) == goneInRow {
		log.Printf("Voice: ElevenLabs said %d times in a row that its voice is gone. Only the backup speaks now.", goneInRow)
	}
}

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
	if b.switched() {
		if audio, err := b.backup.Synthesize(ctx, text); err == nil || ctx.Err() != nil {
			return audio, err
		}
	}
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
			b.note(nil)
			return first, nil
		case backup != nil && backup.err == nil && (late || first != nil):
			if first != nil {
				log.Printf("Voice: %v. The backup voice answered.", first.err)
				b.note(first.err)
				drop(first, firstOut, stopFirst)
			} else {
				log.Printf("Voice: nothing from the first voice after %d ms. The backup voice answered.", b.by.Milliseconds())
				go func() {
					select {
					case got := <-firstOut:
						b.note(got.err)
						drop(got, firstOut, stopFirst)
					case <-time.After(lateReply):
						drop(nil, firstOut, stopFirst)
					}
				}()
			}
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
