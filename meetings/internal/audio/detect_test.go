package audio

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"testing"
)

func TestDetectAudio(t *testing.T) {
	for want, b := range map[string][]byte{
		"ogg/opus": opusContainer(), "mp3": taggedMP3(), "m4a/aac": m4aContainer(false), "wav": wavContainer(),
	} {
		t.Run(want, func(t *testing.T) {
			got, err := Detect(bytes.NewReader(b), int64(len(b)))
			if err != nil || got != want {
				t.Fatalf("Detect = %q, %v; want %q", got, err, want)
			}
		})
	}
}

// Если сохранены реальные образцы кодировщиков, дополнительно проверяем их.
func TestLocalAudioSamples(t *testing.T) {
	for name, want := range map[string]string{
		"sample.ogg": "ogg/opus", "continued.ogg": "ogg/opus", "sample.mp3": "mp3", "free.mp3": "mp3",
		"sample.m4a": "m4a/aac", "cover.m4a": "m4a/aac", "sample.wav": "wav",
	} {
		t.Run(name, func(t *testing.T) {
			b, err := os.ReadFile("testdata/" + name)
			if errors.Is(err, os.ErrNotExist) {
				t.Skip("локальный образец отсутствует")
			}
			if err != nil {
				t.Fatal(err)
			}
			if got, err := Detect(bytes.NewReader(b), int64(len(b))); got != want || err != nil {
				t.Fatalf("Detect = %q, %v; want %q", got, err, want)
			}
		})
	}
}

func TestDetectMP3Variants(t *testing.T) {
	frame := mp3Frame()
	freeFrame := make([]byte, 150)
	copy(freeFrame, []byte{0xff, 0xf3, 0x08, 0xc0}) // Нулевой индекс битрейта.
	for name, recording := range map[string][]byte{
		"single frame": frame,
		"after ID3v2":  append([]byte("ID3\x04\x00\x00\x00\x00\x00\x03abc"), frame...),
		"free format":  bytes.Repeat(freeFrame, 3),
	} {
		t.Run(name, func(t *testing.T) {
			got, err := Detect(bytes.NewReader(recording), int64(len(recording)))
			if err != nil || got != "mp3" {
				t.Fatalf("Detect = %q, %v", got, err)
			}
		})
	}
}

func TestDetectStreamedWAV(t *testing.T) {
	b := wavContainer()
	// FFmpeg при выводе в pipe:1 помечает оба размера как неизвестные.
	binary.LittleEndian.PutUint32(b[4:], 0xffffffff)
	binary.LittleEndian.PutUint32(b[40:], 0xffffffff)
	if got, err := Detect(bytes.NewReader(b), int64(len(b))); got != "wav" || err != nil {
		t.Fatalf("Detect = %q, %v", got, err)
	}
	if _, err := Detect(bytes.NewReader(b[:len(b)-1]), int64(len(b)-1)); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("incomplete PCM sample: %v", err)
	}
}

func TestDetectWithTruncatedTail(t *testing.T) {
	for format, recording := range map[string][]byte{"mp3": taggedMP3(), "ogg/opus": opusContainer()} {
		t.Run(format, func(t *testing.T) {
			b := recording[:len(recording)-1]
			if got, err := Detect(bytes.NewReader(b), int64(len(b))); err != nil || got != format {
				t.Fatalf("Detect = %q, %v; want %q", got, err, format)
			}
		})
	}
}

func TestDetectM4AWithCover(t *testing.T) {
	b := m4aContainer(true)
	if got, err := Detect(bytes.NewReader(b), int64(len(b))); got != "m4a/aac" || err != nil {
		t.Fatalf("Detect = %q, %v", got, err)
	}
}

func TestDetectSurfacesReadFailure(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "closed")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := Detect(f, 44); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("Detect error = %v", err)
	}
}

func TestRejectMalformedAndUnsupportedAudio(t *testing.T) {
	ogg, mp3, m4a, wav := opusContainer(), taggedMP3(), m4aContainer(false), wavContainer()
	for name, b := range map[string][]byte{
		"empty":                          nil,
		"text":                           []byte("a meeting recording"),
		"ogg header only":                ogg[:47],
		"ogg wrong codec":                bytes.Replace(ogg, []byte("OpusHead"), []byte("fishead\x00"), 1),
		"ogg invalid comment header":     bytes.Replace(ogg, []byte("OpusTags"), []byte("comments"), 1),
		"mp3 tag alone":                  []byte(emptyID3Tag),
		"mp3 wrong layer":                bytes.Replace(mp3, []byte{0xff, 0xf3}, []byte{0xff, 0xf5}, 1),
		"mp3 incomplete first frame":     mp3[:len(emptyID3Tag)+len(mp3Frame())-1],
		"free-format empty frames":       bytes.Repeat([]byte{0xff, 0xf3, 0x08, 0xc4}, 3),
		"mp3 invalid synchsafe tag size": append([]byte("ID3\x04\x00\x00\x80\x00\x00\x0a"), mp3[10:]...),
		"m4a brand alone":                m4a[:binary.BigEndian.Uint32(m4a)],
		"m4a truncated movie":            m4a[:len(m4a)-1],
		"m4a unknown sample type":        bytes.Replace(m4a, []byte("mp4a"), []byte("alac"), 1),
		"m4a video track":                bytes.Replace(m4a, []byte("soun"), []byte("vide"), 1),
		"m4a mp3 object type":            bytes.Replace(m4a, []byte{0x40, 0x15}, []byte{0x6b, 0x15}, 1),
		"m4a CELP audio object":          bytes.Replace(m4a, []byte{5, 2, 0x12, 0x08}, []byte{5, 2, 0x42, 0x08}, 1),
		"m4a missing media data":         bytes.Replace(m4a, []byte("mdat"), []byte("free"), 1),
		"wav headers only":               wav[:44],
		"wav truncated data":             wav[:len(wav)-1],
		"wav missing format":             bytes.Replace(wav, []byte("fmt "), []byte("JUNK"), 1),
		"wav missing samples":            bytes.Replace(wav, []byte("data"), []byte("JUNK"), 1),
		"wav zero channels":              bytes.Replace(wav, []byte{1, 0, 1, 0, 0x80, 0x3e}, []byte{1, 0, 0, 0, 0x80, 0x3e}, 1),
	} {
		t.Run(name, func(t *testing.T) {
			got, err := Detect(bytes.NewReader(b), int64(len(b)))
			if got != "" || !errors.Is(err, ErrUnsupported) {
				t.Fatalf("Detect = %q, %v; want unsupported", got, err)
			}
		})
	}
}
