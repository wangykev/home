package main

import (
	"encoding/binary"
	"io"
	"math"
)

// tempo shortens speech while it streams and keeps its pitch, because neither
// ElevenLabs v4 Turbo nor Pocket TTS has a speed setting. It joins overlapping pieces
// where their waves line up best (WSOLA). Sound is mono S16_LE at 16 kHz.
type tempo struct {
	speed float64
	in    []float64
	at    float64   // Where the next piece would start in in, before lining up.
	tail  []float64 // What followed the last piece, which the next one fades in over.
	odd   []byte
}

const (
	tempoHop  = 256 // 16 ms, the new sound in each piece.
	tempoSeek = 128 // How far a piece moves to line up, more than a cycle of most voices.
)

// push returns the sound that is ready. last lets out the rest.
func (t *tempo) push(pcm []byte, last bool) (out []byte) {
	data := append(t.odd, pcm...)
	for ; len(data) > 1; data = data[2:] {
		t.in = append(t.in, float64(int16(binary.LittleEndian.Uint16(data))))
	}
	t.odd = append([]byte(nil), data...)
	const ahead = tempoSeek + 2*tempoHop
	end := len(t.in)
	if last {
		t.in = append(t.in, make([]float64, ahead)...)
	}
	for int(t.at)+ahead <= len(t.in) && (!last || int(t.at) < end) {
		from := int(t.at)
		if t.tail != nil {
			from = t.line(from)
		}
		piece := t.in[from : from+2*tempoHop]
		for i, v := range piece[:tempoHop] {
			if t.tail != nil {
				k := .5 - .5*math.Cos(math.Pi*(float64(i)+.5)/tempoHop)
				v = v*k + t.tail[i]*(1-k)
			}
			out = binary.LittleEndian.AppendUint16(out, uint16(int16(math.Round(v))))
		}
		t.tail = append(t.tail[:0], piece[tempoHop:]...)
		t.at += tempoHop * t.speed
	}
	if used := min(int(t.at)-tempoSeek, len(t.in)); used > 0 {
		t.in = append([]float64(nil), t.in[used:]...)
		t.at -= float64(used)
	}
	return out
}

// line finds the start near from that best continues tail.
func (t *tempo) line(from int) int {
	best, most := from, 0.0
	for start := max(from-tempoSeek, 0); start <= from+tempoSeek; start++ {
		match, power := 0.0, 1.0
		for i, v := range t.tail {
			x := t.in[start+i]
			match += v * x
			power += x * x
		}
		if match /= math.Sqrt(power); match > most {
			best, most = start, match
		}
	}
	return best
}

// sped plays what it reads through a tempo.
type sped struct {
	io.ReadCloser
	tempo tempo
	out   []byte
	err   error
}

func (s *sped) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	block := make([]byte, 4096)
	for len(s.out) == 0 {
		if s.err != nil {
			return 0, s.err
		}
		var n int
		n, s.err = s.ReadCloser.Read(block)
		s.out = s.tempo.push(block[:n], s.err == io.EOF)
	}
	n := copy(p, s.out)
	s.out = s.out[n:]
	return n, nil
}
