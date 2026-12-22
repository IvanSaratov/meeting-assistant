package waveform

import (
	"math"
	"slices"
)

const maxPeakWindows = 1 << 20

// Data содержит длительность записи и до 2048 амплитуд на равных отрезках времени.
type Data struct {
	DurationMS int64
	Peaks      []byte
}

type levels struct {
	rate   int64
	frames int64
	width  int
	filled int
	peak   uint16
	peaks  []uint16
}

func newLevels(rate int) levels {
	return levels{rate: int64(rate), width: max(1, rate/100)}
}

func (l *levels) reserve(frames int64) {
	if frames <= 0 {
		return
	}
	windows := 1 + (frames-1)/int64(l.width)
	l.peaks = make([]uint16, 0, min(windows, maxPeakWindows))
}

func (l *levels) add(sample float64) {
	l.peak = max(l.peak, uint16(math.Round(sample*32768)))
	l.frames++
	l.filled++
	if l.filled < l.width {
		return
	}
	l.peaks = append(l.peaks, l.peak)
	l.filled, l.peak = 0, 0
	// Начинаем с окон по 10 мс. Для длинных записей удваиваем окно,
	// объединяя уже накопленные пики на той же шкале времени.
	if len(l.peaks) == maxPeakWindows {
		for i := range len(l.peaks) / 2 {
			l.peaks[i] = max(l.peaks[2*i], l.peaks[2*i+1])
		}
		l.peaks = l.peaks[:len(l.peaks)/2]
		l.width *= 2
	}
}

func (l *levels) finish() (Data, error) {
	if l.frames == 0 {
		return Data{}, errInvalidAudio
	}
	if l.filled != 0 {
		l.peaks = append(l.peaks, l.peak)
	}
	top := max(1, slices.Max(l.peaks))
	out := make([]byte, min(2048, len(l.peaks)))
	for i := range out {
		group := l.peaks[i*len(l.peaks)/len(out) : (i+1)*len(l.peaks)/len(out)]
		// Корень делает тихие участки заметнее рядом с громкой речью.
		out[i] = byte(math.Round(255 * math.Sqrt(float64(slices.Max(group))/float64(top))))
	}
	ms := (l.frames*1000 + l.rate/2) / l.rate
	return Data{DurationMS: max(1, ms), Peaks: out}, nil
}
