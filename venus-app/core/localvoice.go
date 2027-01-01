package main

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"log"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Kyutai's Pocket TTS is an AI voice that runs on this computer, without a key,
// credits or network. voice/get-voice.sh downloads it. Core starts its server
// when needed and shares one that is already running.
const (
	pocketAddr  = "127.0.0.1:18115"
	pocketVoice = "eve"
	pocketRate  = 24000
)

var localVoiceFailed = errors.New("the voice on this computer didn't start or answer")

type pocketSpeech struct {
	url, voice string       // Without voice, the server uses its own.
	speed      float64      // 0 and 1 leave the voice as it is.
	start      func() error // Starts the server, or nil if that isn't up to Core.

	mu      sync.Mutex
	process atomic.Pointer[os.Process] // The server, if this Core started it.
}

// stop ends the server, which would otherwise keep about 500 MB of memory.
func (s *pocketSpeech) stop() {
	if p := s.process.Load(); p != nil {
		p.Kill()
	}
}

// localSpeech returns nil when Pocket TTS isn't installed in folder.
func localSpeech(folder string) *pocketSpeech {
	found, _ := filepath.Glob(filepath.Join(folder, "pocket-tts*", "pocket-tts*"))
	program := ""
	for _, f := range found {
		if name := filepath.Base(f); name == "pocket-tts" || name == "pocket-tts.exe" {
			program, _ = filepath.Abs(f)
		}
	}
	models, _ := filepath.Abs(filepath.Join(folder, "models"))
	if info, err := os.Stat(models); program == "" || err != nil || !info.IsDir() {
		return nil
	}
	voice := os.Getenv("VENUS_LOCAL_VOICE")
	if voice == "" {
		voice = pocketVoice
	}
	addr, own := pocketAddr, []string{}
	if voice == pocketVoice {
		if quick := quickEve(folder, models); quick != "" {
			// Its own port, because another program's server has the usual Eve.
			addr, voice, own = quickAddr, "", []string{"--default-voice", quick}
		}
	}
	host, port, _ := strings.Cut(addr, ":")
	s := &pocketSpeech{url: "http://" + addr, voice: voice, speed: speedFromEnv("VENUS_LOCAL_SPEED", eveSpeed)}
	s.start = func() error {
		cmd := exec.Command(program, append([]string{"serve", "--host", host, "--port", port, "--quantize"}, own...)...) // Sounds the same, and is twice as fast on a Pi.
		cmd.Env = append(os.Environ(), "HF_HOME="+models, "HF_HUB_DISABLE_TELEMETRY=1", "RAYON_NUM_THREADS=1")           // One worker kept Pi 5 playback gap-free under load.
		if err := cmd.Start(); err != nil {
			return err
		}
		fullSpeed(cmd.Process)
		go cmd.Wait()
		s.process.Store(cmd.Process)
		return nil
	}
	return s
}

// voiceFromEnv picks what speaks through the Pi's speaker. VENUS_LOCAL_SPEECH_DIR
// is the folder get-voice.sh made. The local voice is free and stays available.
func voiceFromEnv() speechSynthesizer {
	online := speechFromEnv()
	folder := os.Getenv("VENUS_LOCAL_SPEECH_DIR")
	if folder == "" {
		return online
	}
	local := localSpeech(folder)
	if local == nil {
		log.Print("VENUS_LOCAL_SPEECH_DIR has no voice in it. Run voice/get-voice.sh. Using ElevenLabs if it has a key.")
	}
	v := pickVoice(os.Getenv("VENUS_SPEECH"), "local", online, local)
	warmUp(v)
	return v
}

// pickVoice follows VENUS_SPEECH, which is "both", "local" or "elevenlabs".
// Both means ElevenLabs with the local voice as backup. A missing voice leaves
// the other one.
func pickVoice(choice, usual string, online speechSynthesizer, local *pocketSpeech) speechSynthesizer {
	switch choice {
	case "both", "local", "elevenlabs":
	default:
		if choice != "" {
			log.Printf("VENUS_SPEECH can be both, local or elevenlabs. Using %s.", usual)
		}
		choice = usual
	}
	switch {
	case local == nil || choice == "elevenlabs":
		return online
	case online == nil || choice == "local":
		return local
	}
	return &backedSpeech{first: online, backup: local, by: jessicaBy}
}

// warmUp starts the local voice's server, if v uses it.
func warmUp(v speechSynthesizer) {
	if b, ok := v.(*backedSpeech); ok {
		v = b.backup
	}
	if local, ok := v.(*pocketSpeech); ok {
		go local.warm()
	}
}

func (s *pocketSpeech) healthy(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.url+"/health", nil)
	if err != nil {
		return false
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	res.Body.Close()
	return res.StatusCode == http.StatusOK
}

// ready starts the server if it isn't running, and waits for it.
func (s *pocketSpeech) ready(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.healthy(ctx) {
		return nil
	}
	if s.start == nil || s.start() != nil {
		return localVoiceFailed
	}
	// Without internet it looks for updates for about 17 seconds first.
	for end := time.Now().Add(25 * time.Second); time.Now().Before(end); {
		if s.healthy(ctx) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	return localVoiceFailed
}

// warm gets the first answer spoken as quickly as the rest.
func (s *pocketSpeech) warm() {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	audio, err := s.Synthesize(ctx, "Hello.")
	if err == nil {
		_, err = io.Copy(io.Discard, audio)
		audio.Close()
	}
	if err != nil {
		log.Printf("Voice: %v. The browser's own voice reads answers until it works.", err)
	}
}

func (s *pocketSpeech) ask(ctx context.Context, text string) (*http.Response, error) {
	form := url.Values{"text": {text}}
	if s.voice != "" {
		form.Set("voice_url", s.voice)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.url+"/tts", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return http.DefaultClient.Do(req)
}

func (s *pocketSpeech) Synthesize(ctx context.Context, text string) (io.ReadCloser, error) {
	parts := pieces(text)
	first, err := s.piece(ctx, parts[0])
	if err != nil {
		return nil, err
	}
	return &joined{ctx: ctx, open: s.piece, now: first, rest: parts[1:]}, nil
}

func (s *pocketSpeech) piece(ctx context.Context, text string) (io.ReadCloser, error) {
	clock := timelineOf(ctx)
	name := clock.next("eve")
	clock.mark(name + " asked")
	res, err := s.ask(ctx, text)
	if err != nil && ctx.Err() == nil {
		if err = s.ready(ctx); err == nil {
			res, err = s.ask(ctx, text)
		}
	}
	if ctx.Err() != nil {
		if err == nil {
			res.Body.Close()
		}
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, localVoiceFailed
	}
	body := bufio.NewReader(res.Body)
	if res.StatusCode != http.StatusOK || !skipHeader(body) {
		res.Body.Close()
		return nil, localVoiceFailed
	}
	clock.mark(name + " first sound")
	var sound io.ReadCloser = &slower{from: body, close: res.Body.Close}
	if s.speed > 1 {
		sound = &sped{ReadCloser: sound, tempo: tempo{speed: s.speed}}
	}
	return markFirst(clock, name+" first word", trim(sound, pauseAfter(text))), nil
}

// skipHeader reads up to the sound in a WAV stream of mono S16_LE at 24 kHz.
func skipHeader(r io.Reader) bool {
	head := make([]byte, 12)
	if _, err := io.ReadFull(r, head); err != nil || string(head[:4]) != "RIFF" || string(head[8:]) != "WAVE" {
		return false
	}
	right := false
	for {
		if _, err := io.ReadFull(r, head[:8]); err != nil {
			return false
		}
		size := binary.LittleEndian.Uint32(head[4:8])
		if string(head[:4]) == "data" {
			return right
		}
		if size > 1024 {
			return false
		}
		part := make([]byte, size+size%2)
		if _, err := io.ReadFull(r, part); err != nil {
			return false
		}
		if string(head[:4]) == "fmt " && size >= 16 {
			right = binary.LittleEndian.Uint16(part) == 1 && binary.LittleEndian.Uint16(part[2:]) == 1 &&
				binary.LittleEndian.Uint32(part[4:]) == pocketRate && binary.LittleEndian.Uint16(part[14:]) == 16
		}
	}
}

/* ---------- 24 kHz to 16 kHz ---------- */

const reach = 16 // Input samples used on each side.

// lowpass keeps what 16 kHz can hold, for output samples that fall on an input
// sample and for those halfway between two.
var lowpass = func() (out [2][2 * reach]float64) {
	for half := range out {
		sum := 0.0
		for i := range out[half] {
			x := float64(i-reach+1) - float64(half)/2 // Distance in input samples.
			v := 1.0
			if x != 0 {
				v = math.Sin(math.Pi*x*2/3) / (math.Pi * x * 2 / 3)
			}
			out[half][i] = v * (.5 + .5*math.Cos(math.Pi*x/(reach+.5)))
			sum += out[half][i]
		}
		for i := range out[half] {
			out[half][i] /= sum
		}
	}
	return
}()

// slower makes two samples of every three, while the sound streams.
type slower struct {
	from  io.Reader
	close func() error
	in    []float64 // Starts reach-1 samples before the next output.
	half  int
	odd   []byte
	out   []byte
	err   error
	begun bool
}

func (s *slower) Close() error { return s.close() }

func (s *slower) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for len(s.out) == 0 {
		if s.err != nil {
			return 0, s.err
		}
		s.fill()
	}
	n := copy(p, s.out)
	s.out = s.out[n:]
	return n, nil
}

func (s *slower) fill() {
	if !s.begun {
		s.begun, s.in = true, make([]float64, reach-1)
	}
	block := make([]byte, 4096)
	n, err := s.from.Read(block)
	data := append(s.odd, block[:n]...)
	for ; len(data) > 1; data = data[2:] {
		s.in = append(s.in, float64(int16(binary.LittleEndian.Uint16(data))))
	}
	s.odd = append([]byte(nil), data...)
	if err != nil {
		if s.err = err; err == io.EOF {
			s.in = append(s.in, make([]float64, reach)...) // Let the last samples out.
		}
	}
	at := 0
	for at+2*reach <= len(s.in) {
		sum := 0.0
		for i, k := range lowpass[s.half] {
			sum += k * s.in[at+i]
		}
		s.out = binary.LittleEndian.AppendUint16(s.out, uint16(int16(math.Round(min(max(sum, -32768), 32767)))))
		// Each output is one and a half input samples further on.
		at += 1 + s.half
		s.half = 1 - s.half
	}
	s.in = append([]float64(nil), s.in[at:]...)
}
