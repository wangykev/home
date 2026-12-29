package main

import (
	"context"
	"errors"
	"io"
)

// Core synthesizes one finalized reply. Voice owns playback and reports when
// it finishes. The caller closes the audio stream and cancels ctx on interruption.
type speechSynthesizer interface {
	Synthesize(ctx context.Context, text string) (io.ReadCloser, error)
}

var errSpeechDisabled = errors.New("speech synthesis is disabled")

// elevenLabs reserves the provider interface while Venus uses terminal replies.
type elevenLabs struct{}

func (elevenLabs) Synthesize(ctx context.Context, text string) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return nil, errSpeechDisabled
}
