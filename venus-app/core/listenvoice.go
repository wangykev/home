package main

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"
)

// Voice has the microphone, Silero and Smart Turn, and Core has the speech
// service and the rules. So Voice sends the sound of a request as it is spoken,
// and gets the words back once it is over. Whisper on the Pi takes over when
// that fails. Nothing is sent before "Hey Venus" or the follow-up window. After
// a request, Voice sends a few more seconds, in case they add something.

const (
	voiceFrame   = frameBytes + 1 // The last byte is how likely it is a voice, in percent.
	notKnown     = 255            // Silero isn't there, so loudness has to do.
	scoreWait    = 1500 * time.Millisecond
	mostListened = 2048 // Bytes of text, as Voice allows.
)

// liveVoice follows the requests Voice sends, one at a time.
type liveVoice struct {
	open func(context.Context) *listening
	tell func(map[string]any)                                 // Sends a message to Voice.
	soon func()                                               // Gets ready to answer, once there are words.
	more func(id, first, second, whole string) map[string]any // Judges what they add, or nil.

	mu      sync.Mutex
	id      string
	frames  chan []byte
	chances chan byte
	scores  chan float64
	cancel  context.CancelFunc
}

// forVoice returns nil when only Whisper can listen.
func (p *panel) forVoice() func(context.Context) *listening {
	if p.hears == nil || p.hears.local {
		return nil
	}
	return func(ctx context.Context) *listening {
		p.chat.mu.Lock()
		last := p.chat.lastText
		p.chat.mu.Unlock()
		return &listening{stream: newLateStream(ctx, p.hears.open), answer: last, steady: p.hears.steady}
	}
}

func (v *liveVoice) begin(outer context.Context, id string) {
	v.end()
	ctx, cancel := context.WithTimeout(outer, 2*mostSpeech)
	frames, chances, scores := make(chan []byte, 1024), make(chan byte, 1024), make(chan float64, 1)
	v.mu.Lock()
	v.id, v.frames, v.chances, v.scores, v.cancel = id, frames, chances, scores, cancel
	v.mu.Unlock()
	l := v.open(ctx)
	l.voice = func([]byte) (float64, error) {
		select {
		case c := <-chances:
			if c <= 100 {
				return float64(c) / 100, nil
			}
		default:
		}
		return 0, errors.New("no Silero")
	}
	l.score = func(ctx context.Context, _ []byte) (float64, error) {
		select {
		case <-scores: // Too late for an earlier pause.
		default:
		}
		v.tell(map[string]any{"type": "judge", "session_id": id})
		select {
		case s := <-scores:
			if s >= 0 {
				return s, nil
			}
		case <-ctx.Done():
		case <-time.After(scoreWait):
		}
		return 0, errors.New("no Smart Turn")
	}
	go func() {
		defer cancel()
		first := ""
		var judging sync.Mutex
		err := l.follow(ctx, frames, func(s string) {
			if s != "" && v.soon != nil {
				v.soon()
			}
		}, func(s string) {
			s = short(printable(heard(s)), mostListened)
			if first == "" {
				first = s
				v.tell(map[string]any{"type": "listened", "session_id": id, "text": s, "ago": l.quiet().Milliseconds(), "crowd": l.others > 15, "sound": l.sound})
				if v.more == nil || first == "" {
					cancel()
				}
				return
			}
			go func() {
				judging.Lock() // One at a time.
				defer judging.Unlock()
				if outer.Err() != nil || !v.hears(id) {
					return
				}
				if m := v.more(id, first, added(first, s), s); m != nil && v.hears(id) {
					v.tell(m)
					if m["type"] == "more" {
						v.end() // One addition is enough.
					}
				}
			}()
		}, func(on bool) { v.tell(map[string]any{"type": "going", "session_id": id, "on": on}) })
		if first != "" || errors.Is(err, context.Canceled) {
			return // Or Voice stopped it.
		}
		reply := map[string]any{"type": "listened", "session_id": id, "text": ""}
		if err != nil {
			log.Printf("Live listening failed, so Whisper takes over: %v", err)
			reply["reason"] = "unavailable"
		}
		v.tell(reply)
	}()
}

// frame takes 32 ms of sound. Anything else, or after the end, is dropped.
func (v *liveVoice) frame(data []byte) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.id == "" || len(data) != voiceFrame || len(v.frames) == cap(v.frames) {
		return
	}
	select {
	case v.chances <- data[frameBytes]:
	default: // Nobody reads them without Silero.
	}
	v.frames <- data[:frameBytes:frameBytes]
}

func (v *liveVoice) sounded(id string, score float64) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if id != v.id {
		return
	}
	select {
	case v.scores <- score:
	default:
	}
}

// hears is whether Voice hasn't moved on from this request.
func (v *liveVoice) hears(id string) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.id == id
}

func (v *liveVoice) end() {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.cancel != nil {
		v.cancel()
	}
	v.id, v.cancel = "", nil
}
