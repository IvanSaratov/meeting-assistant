package audio

import "encoding/binary"

// Границы данных блока ISO BMFF отсчитываются от начала файла. Каждый
// вложенный блок обязан помещаться в границы родительского.
type box struct {
	kind       string
	start, end int64
}

func (f *file) box(off, end int64) (box, bool) {
	if end-off < 8 {
		return box{}, false
	}
	h := f.read(off, 8)
	if h == nil {
		return box{}, false
	}
	size := int64(binary.BigEndian.Uint32(h))
	header := int64(8)
	switch size {
	case 0:
		size = end - off
	case 1:
		if end-off < 16 {
			return box{}, false
		}
		ext := f.read(off+8, 8)
		if ext == nil {
			return box{}, false
		}
		size = int64(binary.BigEndian.Uint64(ext))
		header = 16
	}
	if size < header || size > end-off {
		return box{}, false
	}
	return box{string(h[4:]), off + header, off + size}, true
}

func (f *file) child(parent box, kind string) box {
	for off := parent.start; off < parent.end; {
		b, ok := f.box(off, parent.end)
		if !ok {
			break
		}
		if b.kind == kind {
			return b
		}
		off = b.end
	}
	return box{}
}

func (f *file) m4a() bool {
	var compatible, audio, data bool
	for off := int64(0); off < f.size; {
		b, ok := f.box(off, f.size)
		if !ok {
			return false
		}
		switch b.kind {
		case "ftyp":
			size := b.end - b.start
			if size < 8 || size%4 != 0 || size > 4096 {
				return false
			}
			brands := f.read(b.start, int(size))
			for i := 0; i < len(brands); i += 4 {
				if i == 4 { // Здесь хранится номер версии.
					continue
				}
				switch string(brands[i : i+4]) {
				case "M4A ", "isom", "mp41", "mp42", "iso2", "iso3", "iso4", "iso5", "iso6", "iso7", "iso8", "iso9":
					compatible = true
				}
			}
		case "mdat":
			data = data || b.end > b.start
		case "moov":
			for pos := b.start; pos < b.end; {
				trak, ok := f.box(pos, b.end)
				if !ok {
					return false
				}
				pos = trak.end
				if trak.kind != "trak" {
					continue
				}
				mdia := f.child(trak, "mdia")
				handler := f.child(mdia, "hdlr")
				if handler.end-handler.start < 12 {
					return false
				}
				kind := f.read(handler.start+8, 4)
				if kind == nil {
					return false
				}
				switch string(kind) {
				case "vide":
					return false
				case "soun":
					if !f.aacTrack(mdia) {
						return false
					}
					audio = true
				}
			}
		}
		off = b.end
	}
	return compatible && audio && data
}

func (f *file) aacTrack(mdia box) bool {
	minf := f.child(mdia, "minf")
	stbl := f.child(minf, "stbl")
	stsd := f.child(stbl, "stsd")
	if stsd.end-stsd.start < 8 {
		return false
	}
	h := f.read(stsd.start, 8)
	if h == nil || h[0] != 0 {
		return false
	}
	count := binary.BigEndian.Uint32(h[4:])
	off := stsd.start + 8
	for i := uint32(0); i < count; i++ {
		b, ok := f.box(off, stsd.end)
		if !ok || b.kind != "mp4a" || b.end-b.start < 28 {
			return false
		}
		version := f.read(b.start+8, 2)
		if version == nil {
			return false
		}
		switch binary.BigEndian.Uint16(version) {
		case 0:
			b.start += 28
		case 1:
			b.start += 44
		default:
			return false
		}
		esds := f.child(b, "esds")
		if esds.kind == "" { // Вариант записи в стиле QuickTime.
			esds = f.child(f.child(b, "wave"), "esds")
		}
		size := esds.end - esds.start
		if size < 4 || size > 4096 || !aacDescriptor(f.read(esds.start+4, int(size)-4)) {
			return false
		}
		off = b.end
	}
	return count > 0 && off == stsd.end
}

// Дескриптор MPEG-4 Systems начинается с тега и длины в 1–4 байтах (base-128).
func descriptor(p []byte, tag byte) []byte {
	if len(p) < 2 || p[0] != tag {
		return nil
	}
	size := 0
	for i := 1; i < len(p) && i <= 4; i++ {
		size = size*128 + int(p[i]&127)
		if p[i]&128 == 0 {
			p = p[i+1:]
			if size > len(p) {
				return nil
			}
			return p[:size]
		}
	}
	return nil
}

func aacDescriptor(p []byte) bool {
	es := descriptor(p, 3) // ES_Descriptor
	if len(es) < 3 {
		return false
	}
	off := 3
	if es[2]&0x80 != 0 { // dependsOn_ES_ID
		off += 2
	}
	if es[2]&0x40 != 0 { // URLstring
		if off >= len(es) {
			return false
		}
		off += 1 + int(es[off])
	}
	if es[2]&0x20 != 0 { // OCR_ES_Id
		off += 2
	}
	if off > len(es) {
		return false
	}
	cfg := descriptor(es[off:], 4)       // DecoderConfigDescriptor
	if len(cfg) < 13 || cfg[1]>>2 != 5 { // AudioStream
		return false
	}
	switch cfg[0] {
	case 0x66, 0x67, 0x68: // MPEG-2 AAC Main, LC, SSR
		return true
	case 0x40: // Подтип AAC задан в MPEG-4 AudioSpecificConfig.
		asc := descriptor(cfg[13:], 5)
		if len(asc) < 2 {
			return false
		}
		object := int(asc[0] >> 3)
		if object == 31 {
			object = 32 + int(asc[0]&7)<<3 + int(asc[1]>>5)
		}
		switch object {
		case 1, 2, 3, 4, 5, 6, 17, 19, 20, 23, 29, 39, 42:
			return true
		}
	}
	return false
}
