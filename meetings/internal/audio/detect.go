// Package audio определяет формат загруженной записи по содержимому.
package audio

import (
	"encoding/binary"
	"errors"
	"io"
)

var ErrUnsupported = errors.New("неподдерживаемый или повреждённый формат аудио")

// Detect определяет формат файла по заголовкам контейнера и кодека.
// Для проверки используются только структура и метаданные, без декодирования записи.
func Detect(src io.ReaderAt, size int64) (string, error) {
	f := file{src: src, size: size}
	h := f.read(0, 12)
	if len(h) == 12 {
		switch {
		case string(h[:4]) == "RIFF" && string(h[8:12]) == "WAVE":
			if f.wav(int64(binary.LittleEndian.Uint32(h[4:8])) + 8) {
				return "wav", nil
			}
		case string(h[:4]) == "OggS":
			f.sequential = true
			if f.opus() {
				return "ogg/opus", nil
			}
		case string(h[:3]) == "ID3" || h[0] == 0xff:
			f.sequential = true
			if f.mp3() {
				return "mp3", nil
			}
		case string(h[4:8]) == "ftyp":
			if f.m4a() {
				return "m4a/aac", nil
			}
		}
	}
	if f.err != nil {
		return "", f.err
	}
	return "", ErrUnsupported
}

type file struct {
	src        io.ReaderAt
	size       int64
	reads      int
	err        error
	sequential bool
	window     []byte
	windowOff  int64
}

// Ограничение числа чтений удерживает стоимость разбора даже при длинной
// последовательности пустых блоков или страниц с метаданными.
func (f *file) read(off int64, size int) []byte {
	if f.src == nil || off < 0 || off > f.size || int64(size) > f.size-off || f.err != nil {
		return nil
	}
	nread := size
	if f.sequential {
		// В MP3 и Ogg заголовки идут последовательно. Читаем их блоками, чтобы
		// запись с десятками тысяч коротких кадров не требовала столько же ReadAt.
		shift := off - f.windowOff
		if shift >= 0 && shift <= int64(len(f.window))-int64(size) {
			return f.window[shift : shift+int64(size)]
		}
		nread = int(min(f.size-off, 32<<10))
	} else {
		if f.reads >= 8192 {
			return nil
		}
		f.reads++
	}
	p := make([]byte, nread)
	n, err := f.src.ReadAt(p, off)
	if n != nread {
		if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
			f.err = err
		}
		return nil
	}
	if f.sequential {
		f.window, f.windowOff = p, off
	}
	return p[:size]
}

func (f *file) wav(end int64) bool {
	if end == 0xffffffff+8 {
		end = f.size
	}
	if end > f.size {
		return false
	}
	var format bool
	var sampleSize, sampleBytes int64
	for off := int64(12); off <= end-8; {
		header := f.read(off, 8)
		if header == nil {
			return false
		}
		size := int64(binary.LittleEndian.Uint32(header[4:]))
		off += 8
		if size == 0xffffffff && string(header[:4]) == "data" {
			size = end - off
		}
		if size > end-off {
			return false
		}
		switch string(header[:4]) {
		case "fmt ":
			if size < 16 {
				return false
			}
			fmt := f.read(off, 16)
			if fmt == nil {
				return false
			}
			tag := binary.LittleEndian.Uint16(fmt)
			channels := binary.LittleEndian.Uint16(fmt[2:])
			rate := binary.LittleEndian.Uint32(fmt[4:])
			align := binary.LittleEndian.Uint16(fmt[12:])
			if tag == 0 || channels == 0 || rate == 0 || align == 0 {
				return false
			}
			if tag == 1 || tag == 3 { // Несжатый PCM или IEEE float.
				bits := uint32(binary.LittleEndian.Uint16(fmt[14:]))
				if bits == 0 || uint32(channels)*((bits+7)/8) != uint32(align) {
					return false
				}
				sampleSize = int64(align)
			}
			if tag == 0xfffe && size < 40 { // WAVE_FORMAT_EXTENSIBLE.
				return false
			}
			format = true
		case "data":
			sampleBytes = size
		}
		if format && sampleBytes > 0 {
			return sampleSize == 0 || sampleBytes%sampleSize == 0
		}
		off += size + size%2 // Блоки RIFF начинаются с чётного байта.
	}
	return false
}
