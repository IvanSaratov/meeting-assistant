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
	head, ok := f.oggPage(0)
	if !ok || head.flags != 2 || head.seq != 0 || head.end-head.start < 19 {
		return false
	}
	// Первая страница потока должна содержать только один пакет OpusHead.
	last := len(head.lacing) - 1
	if head.lacing[last] == 255 || bytes.Count(head.lacing[:last], []byte{255}) != last {
		return false
	}
	h := f.read(head.start, 19)
	if h == nil || string(h[:8]) != "OpusHead" || h[8] == 0 || h[8] > 15 || h[9] == 0 {
		return false
	}
	if h[18] == 0 && h[9] > 2 || h[18] != 0 && head.end-head.start < 21+int64(h[9]) {
		return false
	}
	// Для распознавания достаточно начала OpusTags на следующей странице.
	tags, ok := f.oggPage(head.end)
	return ok && tags.flags == 0 && tags.serial == head.serial && tags.seq == 1 &&
		tags.lacing[0] >= 8 && string(f.read(tags.start, 8)) == "OpusTags"
}
