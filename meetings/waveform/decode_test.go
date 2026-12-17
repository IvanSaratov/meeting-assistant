package waveform

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"testing"
)

func wavePCM(rate, channels int, samples []int16) []byte {
	b := make([]byte, 44+2*len(samples))
	copy(b, "RIFF")
	binary.LittleEndian.PutUint32(b[4:], uint32(len(b)-8))
	copy(b[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(b[16:], 16)
	binary.LittleEndian.PutUint16(b[20:], 1)
	binary.LittleEndian.PutUint16(b[22:], uint16(channels))
	binary.LittleEndian.PutUint32(b[24:], uint32(rate))
	binary.LittleEndian.PutUint32(b[28:], uint32(rate*channels*2))
	binary.LittleEndian.PutUint16(b[32:], uint16(2*channels))
	binary.LittleEndian.PutUint16(b[34:], 16)
	copy(b[36:], "data")
	binary.LittleEndian.PutUint32(b[40:], uint32(2*len(samples)))
	for i, sample := range samples {
		binary.LittleEndian.PutUint16(b[44+i*2:], uint16(sample))
	}
	return b
}

func TestDecodeWAV(t *testing.T) {
	// Первый пик только в правом канале, последний — в неполном окне.
	samples := make([]int16, 2*336)
	samples[1], samples[len(samples)-2] = -32768, 8192
	got, err := Decode(t.Context(), bytes.NewReader(wavePCM(16000, 2, samples)))
	if err != nil || got.DurationMS != 21 || !bytes.Equal(got.Peaks, []byte{255, 0, 128}) {
		t.Fatalf("waveform: %+v, %v", got, err)
	}
}

func TestDecodeMP3(t *testing.T) {
	// Два кадра MPEG-1 Layer III без звука, 128 кбит/с, 44,1 кГц.
	frame := make([]byte, 417)
	copy(frame, []byte{0xff, 0xfb, 0x90, 0})
	got, err := Decode(t.Context(), bytes.NewReader(bytes.Repeat(frame, 2)))
	if err != nil || got.DurationMS != 52 || !bytes.Equal(got.Peaks, make([]byte, 6)) {
		t.Fatalf("waveform: %+v, %v", got, err)
	}
}

func TestLongWaveform(t *testing.T) {
	// При 100 Гц достаточно одного сэмпла на окно. За четыре часа окна укрупнятся.
	for _, hours := range []int{2, 4} {
		levels := newLevels(100)
		frames := hours * 3600 * 100
		for i := range frames {
			if i == 0 || i == frames/2 || i == frames-1 {
				levels.add(1)
			} else {
				levels.add(0)
			}
		}
		got, err := levels.finish()
		want := make([]byte, 2048)
		want[0], want[1024], want[2047] = 255, 255, 255
		if err != nil || got.DurationMS != int64(hours)*3600000 || !bytes.Equal(got.Peaks, want) {
			t.Fatalf("%d hours: got %d ms, %d peaks, err: %v", hours, got.DurationMS, len(got.Peaks), err)
		}
	}
}

func TestDecodeInvalidAudio(t *testing.T) {
	wav := wavePCM(16000, 1, make([]int16, 3000))
	badFormat := bytes.Clone(wav)
	binary.LittleEndian.PutUint16(badFormat[20:], 0xfffe)
	for _, tc := range []struct {
		name  string
		input []byte
	}{
		{"unknown", []byte("this is not an audio file")},
		{"empty", wavePCM(16000, 1, nil)},
		{"missing tail", wav[:len(wav)-2]},
		{"partial sample", wav[:len(wav)-1]},
		{"zero rate", wavePCM(0, 1, []int16{1})},
		{"missing stereo channel", wavePCM(16000, 2, []int16{1, 2, 3})},
		{"bad metadata", []byte("RIFF1234WAVEJUNK\xff\xff\xff\x7f")},
		{"short extensible format", badFormat},
		{"bad tag", []byte("ID3\x03\x00\x00\x7f\x7f\x7f\x7fxx")},
		{"bad m4a", []byte("1234ftypM4A ")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Decode(t.Context(), bytes.NewReader(tc.input))
			if err == nil || len(got.Peaks) != 0 || got.DurationMS != 0 {
				t.Fatalf("got %d peaks and %d ms, err: %v", len(got.Peaks), got.DurationMS, err)
			}
		})
	}
}

type interruptReader struct {
	io.ReadSeeker
	cancel context.CancelFunc
}

func (r interruptReader) Read(p []byte) (int, error) {
	n, err := r.ReadSeeker.Read(p)
	if n > 1024 {
		r.cancel()
	}
	return n, err
}

func TestDecodeCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	src := bytes.NewReader(wavePCM(16000, 1, make([]int16, 10000)))
	got, err := Decode(ctx, interruptReader{src, cancel})
	if !errors.Is(err, context.Canceled) || len(got.Peaks) != 0 {
		t.Fatalf("got %d peaks, err: %v", len(got.Peaks), err)
	}
}
