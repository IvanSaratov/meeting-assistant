package audio

import (
	"bytes"
	"encoding/binary"
)

func (f *file) mp3() bool {
	end := f.mp3End()
	var first []byte
	var freeSize int64
	for off := int64(0); off < end; {
		h := f.read(off, 4)
		if h == nil {
			return false
		}
		if string(h[:3]) == "ID3" {
			next, ok := f.id3End(off)
			if !ok || next > end {
				return false
			}
			off = next
			continue
		}
		if first == nil {
			first = h
			if h[2]>>4 == 0 {
				freeSize = f.freeFrameSize(off, end, h)
				if freeSize == 0 {
					return false
				}
			}
		} else if !sameMP3Stream(first, h) {
			return false
		}
		size := layer3FrameSize(h, freeSize)
		if size <= 0 || size > end-off {
			return false
		}
		off += size
	}
	return first != nil
}

// Теги APE и ID3v1 можно определить с конца файла, оставив в середине
// только кадры MPEG и теги ID3v2, у которых есть собственная длина.
func (f *file) mp3End() int64 {
	end := f.size
	if string(f.read(end-128, 3)) == "TAG" {
		end -= 128
	}
	footer := f.read(end-32, 32)
	if footer == nil || string(footer[:8]) != "APETAGEX" {
		return end
	}
	version := binary.LittleEndian.Uint32(footer[8:])
	size := int64(binary.LittleEndian.Uint32(footer[12:]))
	flags := binary.LittleEndian.Uint32(footer[20:])
	if (version != 2000 && version != 1000) || size < 32 || size > end || flags&(1<<29) != 0 {
		return end
	}
	start := end - size
	if flags&(1<<31) != 0 {
		if string(f.read(start-32, 8)) != "APETAGEX" {
			return end
		}
		start -= 32
	}
	return start
}

func (f *file) id3End(off int64) (int64, bool) {
	h := f.read(off, 10)
	if h == nil || h[3] < 2 || h[3] > 4 || h[4] == 0xff {
		return 0, false
	}
	var size int64
	for _, b := range h[6:] {
		if b > 127 {
			return 0, false
		}
		size = size*128 + int64(b)
	}
	start := off + 10
	if size > f.size-start {
		return 0, false
	}
	end := start + size
	if h[3] == 4 && h[5]&0x10 != 0 {
		footer := f.read(end, 10)
		if footer == nil || string(footer[:3]) != "3DI" || !bytes.Equal(footer[3:], h[3:]) {
			return 0, false
		}
		end += 10
	}
	return end, true
}

func sameMP3Stream(first, next []byte) bool {
	return len(next) == 4 && next[0] == 0xff && next[1]&0xfe == first[1]&0xfe &&
		next[2]&0x0c == first[2]&0x0c && (next[2]>>4 == 0) == (first[2]>>4 == 0)
}

// Для free-format в заголовке нет битрейта. Определяем размер по трём
// последовательным заголовкам, учитывая дополнительный байт выравнивания.
func (f *file) freeFrameSize(off, end int64, first []byte) int64 {
	// Даже кратчайший кадр содержит 4 байта заголовка и 9 байтов side information.
	for gap := int64(13); gap <= 8192 && gap <= (end-off)/2; gap++ {
		next := f.read(off+gap, 4)
		if !sameMP3Stream(first, next) {
			continue
		}
		base := gap - int64(first[2]>>1&1)
		third := off + gap + base + int64(next[2]>>1&1)
		if third < end && sameMP3Stream(first, f.read(third, 4)) {
			return base
		}
	}
	return 0
}

func layer3FrameSize(h []byte, freeSize int64) int64 {
	if len(h) != 4 {
		return -1
	}
	version := h[1] >> 3 & 3
	bitrate := h[2] >> 4
	freq := h[2] >> 2 & 3
	if h[0] != 0xff || h[1]&0xe6 != 0xe2 || version == 1 || bitrate == 15 || freq == 3 {
		return -1
	}
	rate := [...]int64{44100, 48000, 32000}[freq]
	padding := int64(h[2] >> 1 & 1)
	if bitrate == 0 {
		return freeSize + padding
	}
	if version == 3 {
		kbps := [...]int64{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320}[bitrate]
		return 144000*kbps/rate + padding
	}
	rate /= 2 // MPEG-2
	if version == 0 {
		rate /= 2 // MPEG-2.5
	}
	kbps := [...]int64{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160}[bitrate]
	return 72000*kbps/rate + padding
}
