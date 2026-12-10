package audio

import "bytes"

func (f *file) mp3() bool {
	for off := int64(0); ; {
		h := f.read(off, 4)
		if h == nil {
			return false
		}
		if string(h[:3]) == "ID3" {
			next, ok := f.id3End(off)
			if !ok {
				return false
			}
			off = next
			continue
		}
		size := layer3FrameSize(h)
		if size == 0 {
			return f.hasFreeFrame(off, h)
		}
		return size > 0 && size <= f.size-off
	}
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

func sameFreeMP3Stream(first, next []byte) bool {
	return next[0] == 0xff && next[1]&0xfe == first[1]&0xfe &&
		next[2]&0xfc == first[2]&0xfc && next[3]&3 != 2
}

// Размер кадра free-format определяем по трём заголовкам в начале потока.
func (f *file) hasFreeFrame(off int64, first []byte) bool {
	const maxFrameSize = 8192
	prefix := f.read(off, int(min(f.size-off, 2*maxFrameSize+5)))
	// Даже у кратчайшего кадра 4 байта заголовка и 9 байтов служебных данных.
	for gap := 13; gap <= maxFrameSize && gap+4 <= len(prefix); gap++ {
		next := prefix[gap : gap+4]
		if !sameFreeMP3Stream(first, next) {
			continue
		}
		nextSize := gap - int(first[2]>>1&1) + int(next[2]>>1&1)
		third := gap + nextSize
		if third+4 <= len(prefix) && sameFreeMP3Stream(first, prefix[third:third+4]) {
			return true
		}
	}
	return false
}

func layer3FrameSize(h []byte) int64 {
	version := h[1] >> 3 & 3
	bitrate := h[2] >> 4
	freq := h[2] >> 2 & 3
	if h[0] != 0xff || h[1]&0xe6 != 0xe2 || version == 1 || bitrate == 15 || freq == 3 || h[3]&3 == 2 {
		return -1
	}
	if bitrate == 0 {
		return 0
	}
	rate := [...]int64{44100, 48000, 32000}[freq]
	padding := int64(h[2] >> 1 & 1)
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
