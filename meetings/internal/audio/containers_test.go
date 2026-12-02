package audio

import (
	"bytes"
	"encoding/binary"
)

// Данные для unit-тестов строятся из заголовков и блоков контейнера.
// Детектор читает их структуру и не декодирует звук.
func wavContainer() []byte {
	const samples = 4
	b := make([]byte, 44+samples)
	copy(b, "RIFF")
	binary.LittleEndian.PutUint32(b[4:], uint32(len(b)-8))
	copy(b[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(b[16:], 16)
	binary.LittleEndian.PutUint16(b[20:], 1) // PCM, mono, 16 kHz, 16 bit.
	binary.LittleEndian.PutUint16(b[22:], 1)
	binary.LittleEndian.PutUint32(b[24:], 16000)
	binary.LittleEndian.PutUint32(b[28:], 32000)
	binary.LittleEndian.PutUint16(b[32:], 2)
	binary.LittleEndian.PutUint16(b[34:], 16)
	copy(b[36:], "data")
	binary.LittleEndian.PutUint32(b[40:], samples)
	return b
}

const emptyID3Tag = "ID3\x04\x00\x00\x00\x00\x00\x00"

func mp3Frame() []byte {
	// MPEG-2 Layer III, 24 kbit/s, 16 kHz: 72 * 24000 / 16000 = 108.
	b := make([]byte, 108)
	copy(b, []byte{0xff, 0xf3, 0x38, 0xc0})
	return b
}

func taggedMP3() []byte {
	return append([]byte(emptyID3Tag), bytes.Repeat(mp3Frame(), 3)...)
}

func opusPage(seq uint32, flags byte, segment []byte) []byte {
	page := make([]byte, 28)
	copy(page, "OggS")
	page[5] = flags
	binary.LittleEndian.PutUint32(page[14:], 1) // Один логический поток.
	binary.LittleEndian.PutUint32(page[18:], seq)
	page[26] = 1
	page[27] = byte(len(segment))
	page = append(page, segment...)

	// Ogg использует прямой CRC-32 с нулевым начальным значением.
	var crc uint32
	for _, v := range page {
		crc ^= uint32(v) << 24
		for range 8 {
			if crc&0x80000000 != 0 {
				crc = crc<<1 ^ 0x04c11db7
			} else {
				crc <<= 1
			}
		}
	}
	binary.LittleEndian.PutUint32(page[22:], crc)
	return page
}

func opusContainer(continued bool) []byte {
	header := make([]byte, 19)
	copy(header, "OpusHead")
	header[8], header[9] = 1, 1 // Версия заголовка и число каналов.
	tags := make([]byte, 16)
	copy(tags, "OpusTags")
	b := append(opusPage(0, 2, header), opusPage(1, 0, tags)...)
	packet := []byte{0xf8, 0xff, 0xfe}
	if continued {
		b = append(b, opusPage(2, 0, make([]byte, 255))...)
		b = append(b, opusPage(3, 1, []byte{0})...)
		return append(b, opusPage(4, 4, packet)...)
	}
	return append(b, opusPage(2, 4, packet)...)
}

func mp4Box(kind string, contents ...[]byte) []byte {
	b := make([]byte, 8)
	copy(b[4:], kind)
	for _, part := range contents {
		b = append(b, part...)
	}
	binary.BigEndian.PutUint32(b, uint32(len(b)))
	return b
}

func m4aContainer(withCover bool) []byte {
	brand := mp4Box("ftyp", []byte("M4A \x00\x00\x00\x00isom"))
	// Дескриптор потока содержит DecoderConfig и AudioSpecificConfig (AAC-LC, mono).
	config := make([]byte, 13)
	config[0], config[1] = 0x40, 0x15
	config = append(config, 5, 2, 0x12, 0x08)
	es := append([]byte{0, 1, 0, 4, byte(len(config))}, config...)
	esds := mp4Box("esds", make([]byte, 4), []byte{3, byte(len(es))}, es)
	entry := make([]byte, 28)
	binary.BigEndian.PutUint16(entry[6:], 1)
	binary.BigEndian.PutUint16(entry[16:], 1)
	binary.BigEndian.PutUint16(entry[18:], 16)
	binary.BigEndian.PutUint32(entry[24:], 44100<<16)
	stsd := mp4Box("stsd", []byte{0, 0, 0, 0, 0, 0, 0, 1}, mp4Box("mp4a", entry, esds))
	handler := mp4Box("hdlr", make([]byte, 8), []byte("soun"), make([]byte, 12))
	media := mp4Box("mdia", handler, mp4Box("minf", mp4Box("stbl", stsd)))
	track := mp4Box("trak", media)
	var metadata []byte
	if withCover {
		art := mp4Box("data", []byte{0, 0, 0, 13, 0, 0, 0, 0, 0xff, 0xd8, 0xff, 0xd9})
		metadata = mp4Box("udta", mp4Box("meta", make([]byte, 4), mp4Box("ilst", mp4Box("covr", art))))
	}
	return bytes.Join([][]byte{brand, mp4Box("mdat", []byte{1}), mp4Box("moov", track, metadata)}, nil)
}
