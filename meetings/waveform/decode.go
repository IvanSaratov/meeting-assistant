package waveform

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"math"

	"github.com/gopxl/beep/v2"
	"github.com/gopxl/beep/v2/mp3"
	"github.com/gopxl/beep/v2/wav"
	"github.com/tphakala/go-m4a/aacm4a"
)

var errInvalidAudio = errors.New("invalid or unsupported audio")

// Decode читает WAV, MP3 или M4A с AAC-LC. Вызывающий код перематывает файл
// в начало перед вызовом и закрывает его после чтения.
func Decode(ctx context.Context, src io.ReadSeeker) (data Data, err error) {
	// Повреждённый файл может вызвать панику в стороннем декодере.
	defer func() {
		if recover() != nil {
			data, err = Data{}, errInvalidAudio
		}
		if ctx.Err() != nil {
			data, err = Data{}, ctx.Err()
		}
	}()
	input := audioReader{src, ctx}
	var header [12]byte
	if _, err := input.Read(header[:]); err != nil {
		return Data{}, err
	}
	if _, err := src.Seek(0, io.SeekStart); err != nil {
		return Data{}, err
	}

	var stream beep.StreamSeekCloser
	var format beep.Format
	switch {
	case string(header[4:8]) == "ftyp":
		return decodeM4A(input)
	case string(header[:4]) == "RIFF" && string(header[8:]) == "WAVE":
		size, err := wavDataSize(input)
		if err != nil {
			return Data{}, err
		}
		stream, format, err = wav.Decode(input)
		if err != nil || format.NumChannels > 2 || stream.Len()*format.Width() != size {
			return Data{}, errInvalidAudio
		}
	case string(header[:3]) == "ID3", header[0] == 0xff && header[1]&0xe0 == 0xe0:
		// Декодер MP3 выделяет буфер по размеру тега ID3.
		// Ограничиваем его 16 МиБ по старшим семи битам размера.
		if string(header[:3]) == "ID3" && header[6] > 7 {
			return Data{}, errInvalidAudio
		}
		stream, format, err = mp3.Decode(io.NopCloser(input))
		if err != nil {
			return Data{}, err
		}
	default:
		return Data{}, errInvalidAudio
	}
	defer stream.Close()
	if format.SampleRate <= 0 {
		return Data{}, errInvalidAudio
	}
	levels := newLevels(int(format.SampleRate))
	levels.reserve(int64(stream.Len()))
	var buf [2048][2]float64
	for {
		n, ok := stream.Stream(buf[:])
		if err := stream.Err(); err != nil {
			return Data{}, err
		}
		for _, frame := range buf[:n] {
			levels.add(max(math.Abs(frame[0]), math.Abs(frame[1])))
		}
		if !ok {
			return levels.finish()
		}
		if n == 0 {
			return Data{}, io.ErrUnexpectedEOF
		}
	}
}

type audioReader struct {
	io.ReadSeeker
	ctx context.Context
}

func (r audioReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	// Beep ожидает целое число кадров PCM при каждом чтении WAV.
	return io.ReadFull(r.ReadSeeker, p)
}

// Beep резервирует память под служебные блоки до их чтения.
// Ограничиваем суммарный размер заголовка, не загружая сами блоки.
func wavDataSize(src audioReader) (int, error) {
	var chunk [8]byte
	for pos := int64(12); pos < 16<<20; {
		if _, err := src.Seek(pos, io.SeekStart); err != nil {
			return 0, err
		}
		if _, err := src.Read(chunk[:]); err != nil {
			return 0, err
		}
		size := binary.LittleEndian.Uint32(chunk[4:])
		switch string(chunk[:4]) {
		case "data":
			_, err := src.Seek(0, io.SeekStart)
			return int(size), err
		case "fmt ":
			// Для WAVEFORMATEXTENSIBLE Beep всегда читает 40 байт.
			// Размер должен совпасть, иначе разойдутся границы следующих блоков.
			if _, err := src.Read(chunk[:2]); err != nil {
				return 0, err
			}
			extensible := binary.LittleEndian.Uint16(chunk[:2]) == 0xfffe
			if (extensible && size != 40) || (!extensible && size != 16 && size != 18) {
				return 0, errInvalidAudio
			}
		}
		// Блоки RIFF выравниваются до чётного числа байтов.
		pos += 8 + int64(size) + int64(size%2)
	}
	return 0, errInvalidAudio
}

func decodeM4A(src io.ReadSeeker) (Data, error) {
	decoder, info, err := aacm4a.NewDecoder(src)
	if err != nil {
		return Data{}, err
	}
	if info.Channels < 1 || info.Channels > 2 || info.SampleRate <= 0 {
		return Data{}, errInvalidAudio
	}
	// Декодер AAC выдаёт и задержку кодера, и дополнение последнего кадра.
	stride := info.Channels * 2
	if _, err := io.CopyN(io.Discard, decoder, info.EncoderDelay*int64(stride)); err != nil {
		return Data{}, err
	}
	limit := int64(math.Round(info.Duration.Seconds() * float64(info.SampleRate)))
	levels := newLevels(info.SampleRate)
	levels.reserve(limit)
	var buf [4096]byte
	for {
		n, err := decoder.Read(buf[:])
		if n%stride != 0 {
			return Data{}, io.ErrUnexpectedEOF
		}
		for i := 0; i < n; i += stride {
			if limit > 0 && levels.frames >= limit {
				return levels.finish()
			}
			var peak float64
			for j := i; j < i+stride; j += 2 {
				sample := int16(binary.LittleEndian.Uint16(buf[j:]))
				peak = max(peak, math.Abs(float64(sample))/32768)
			}
			levels.add(peak)
		}
		if err == io.EOF {
			return levels.finish()
		}
		if err != nil {
			return Data{}, err
		}
	}
}
