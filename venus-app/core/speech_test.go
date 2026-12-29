package main

import (
	"context"
	"errors"
	"testing"
)

func TestElevenLabsPlaceholder(t *testing.T) {
	var provider speechSynthesizer = elevenLabs{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if audio, err := provider.Synthesize(ctx, "Hello."); audio != nil || !errors.Is(err, errSpeechDisabled) {
		t.Fatal("disabled provider must return a disabled error without audio")
	}
	cancel()
	if audio, err := provider.Synthesize(ctx, "Hello."); audio != nil || !errors.Is(err, context.Canceled) {
		t.Fatal("cancelled turn must return the context error without audio")
	}
}
