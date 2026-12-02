package audio

import (
	"bytes"
	"encoding/binary"
)

type oggPage struct {
	flags  byte
	serial uint32
	seq    uint32
	lacing []byte
	start  int64
	end    int64
}

func (f *file) oggPage(off int64) (oggPage, bool) {
	h := f.read(off, 27)
	if h == nil || string(h[:4]) != "OggS" || h[4] != 0 || h[26] == 0 {
		return oggPage{}, false
	}
	lacing := f.read(off+27, int(h[26]))
	if lacing == nil {
		return oggPage{}, false
	}
	start := off + 27 + int64(len(lacing))
	var size int64
	for _, v := range lacing {
		size += int64(v)
	}
	if size > f.size-start {
		return oggPage{}, false
	}
	return oggPage{h[5], binary.LittleEndian.Uint32(h[14:]), binary.LittleEndian.Uint32(h[18:]), lacing, start, start + size}, true
}

func (f *file) opus() bool {
	for off := int64(0); off < f.size; {
		end, ok := f.opusStream(off)
		if !ok {
			return false
		}
		off = end
	}
	return true
}

func (f *file) opusStream(off int64) (int64, bool) {
	head, ok := f.oggPage(off)
	if !ok || head.flags != 2 || head.seq != 0 || head.end-head.start < 19 {
		return 0, false
	}
	// Первая страница потока должна содержать только один пакет OpusHead.
	last := len(head.lacing) - 1
	if head.lacing[last] == 255 || bytes.Count(head.lacing[:last], []byte{255}) != last {
		return 0, false
	}
	h := f.read(head.start, 19)
	if h == nil || string(h[:8]) != "OpusHead" || h[8] == 0 || h[8] > 15 || h[9] == 0 {
		return 0, false
	}
	if h[18] == 0 && h[9] > 2 || h[18] != 0 && head.end-head.start < 21+int64(h[9]) {
		return 0, false
	}
	// Пакет OpusTags может занять несколько страниц, особенно при наличии
	// обложки. Переходим к аудиоданным по таблицам размеров сегментов.
	prev := head
	for {
		page, ok := f.oggPage(prev.end)
		if !ok || page.serial != head.serial || page.seq != prev.seq+1 {
			return 0, false
		}
		if prev.seq == 0 {
			if page.flags != 0 || page.end-page.start < 8 || string(f.read(page.start, 8)) != "OpusTags" {
				return 0, false
			}
		} else if page.flags != 1 {
			return 0, false
		}
		prev = page
		if page.lacing[len(page.lacing)-1] != 255 {
			break
		}
	}
	var continuation byte
	for {
		data, ok := f.oggPage(prev.end)
		if !ok || data.serial != head.serial || data.seq != prev.seq+1 || data.flags&^4 != continuation {
			return 0, false
		}
		if data.end == data.start && continuation == 0 {
			return 0, false
		}
		continuation = 0
		if data.lacing[len(data.lacing)-1] == 255 {
			continuation = 1
		}
		if data.flags&4 != 0 {
			return data.end, continuation == 0
		}
		prev = data
	}
}
