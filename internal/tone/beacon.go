package tone

import "math"

// The ID beacon says which phone and which line is sending. It repeats a 600 ms cycle of
// three 200 ms symbols: phone tone, phone tone, line tone. The phone tone is
// IDFreq(phone); the line tone is IDFreq(phone+1+line), so it never equals the phone tone.
// A receiver identifies the phone as the tone it hears most often and the line from
// the second one. Symbols are plain sine tones, so they survive every codec (G.729 and
// low-bitrate Opus included), and phase stays continuous across symbol changes.
const (
	BeaconSymbolMS = 200
	MaxLines       = 4 // line tones are only decoded for lines 0..MaxLines-1
	beaconCycle    = 3 // symbols per cycle
)

// LineFreqIndex is the IDFreqs index of the line tone for phone and line.
func LineFreqIndex(phone, line int) int { return mod(phone+1+line, len(IDFreqs)) }

func mod(a, n int) int { return ((a % n) + n) % n }

// Beacon generates the beacon for one phone and line.
type Beacon struct {
	Phone, Line int
	Rate        float64
	Amplitude   float64 // 0..1 of full scale
	pos         int     // sample position in the cycle
	phase       float64
}

// NewBeacon makes the ID beacon of a phone's line at rate Hz.
func NewBeacon(phone, line int, rate, amplitude float64) *Beacon {
	return &Beacon{Phone: phone, Line: line, Rate: rate, Amplitude: amplitude}
}

// Fill writes the next samples of the beacon into pcm.
func (b *Beacon) Fill(pcm []int16) {
	sym := int(b.Rate) * BeaconSymbolMS / 1000
	freqs := [beaconCycle]float64{IDFreq(b.Phone), IDFreq(b.Phone), IDFreqs[LineFreqIndex(b.Phone, b.Line)]}
	amp := b.Amplitude * 32767
	for i := range pcm {
		f := freqs[(b.pos/sym)%beaconCycle]
		pcm[i] = int16(amp * math.Sin(b.phase))
		b.phase += 2 * math.Pi * f / b.Rate
		if b.phase > 2*math.Pi {
			b.phase -= 2 * math.Pi
		}
		b.pos = (b.pos + 1) % (sym * beaconCycle)
	}
}

// BeaconHeard is what a BeaconDetector currently hears.
type BeaconHeard struct {
	Phone   int     // phone index (into IDFreqs), -1 if no beacon is clearly present
	Line    int     // line index, -1 if unknown (no line tone, or not a valid line)
	LevelDB float64 // dBFS of the phone tone
	Blocks  int     // blocks in the window
}

// Clear reports whether a beacon was clearly heard.
func (h BeaconHeard) Clear() bool { return h.Phone >= 0 }

// BeaconDetector classifies 100 ms blocks by their dominant ID tone over a sliding
// 1.2 s window (two beacon cycles). Blocks that straddle two symbols, or hold anything
// but one clean tone, are ignored.
type BeaconDetector struct {
	Rate   float64
	block  []int16
	n      int
	ring   [12]blockResult
	head   int
	filled int

	bank     *goertzelBank // the ID tones below Nyquist, built for bankRate
	bankRate float64
	bankIdx  []int     // bank filter -> IDFreqs index
	pow      []float64 // last block's powers, by bank filter
}

type blockResult struct {
	idx   int // dominant tone, -1 if the block is not one clean tone
	power float64
}

const (
	beaconMinDB    = -40.0 // tone must be louder than this
	beaconMarginDB = 10.0  // and this much louder than every other ID tone
	beaconMinPhone = 4     // clean blocks of the phone tone needed in the window
	beaconMinLine  = 2     // clean blocks of the line tone needed
)

// NewBeaconDetector makes a detector for audio at rate Hz.
func NewBeaconDetector(rate float64) *BeaconDetector {
	return &BeaconDetector{Rate: rate, block: make([]int16, int(rate)/10)}
}

// Write feeds received audio to the detector.
func (d *BeaconDetector) Write(pcm []int16) {
	for len(pcm) > 0 {
		c := copy(d.block[d.n:], pcm)
		d.n += c
		pcm = pcm[c:]
		if d.n < len(d.block) {
			continue
		}
		d.n = 0
		d.ring[d.head] = d.classify()
		d.head = (d.head + 1) % len(d.ring)
		d.filled = min(d.filled+1, len(d.ring))
	}
}

func (d *BeaconDetector) classify() blockResult {
	if d.bank == nil || d.bankRate != d.Rate {
		var freqs []float64
		d.bankIdx = d.bankIdx[:0]
		for i, f := range IDFreqs {
			if f < d.Rate/2 {
				freqs = append(freqs, f)
				d.bankIdx = append(d.bankIdx, i)
			}
		}
		d.bank, d.bankRate, d.pow = newGoertzelBank(freqs, d.Rate), d.Rate, make([]float64, len(freqs))
	}
	d.bank.powers(d.block, d.pow)
	best, second := -1, -1
	var pb, ps float64
	for j, p := range d.pow {
		i := d.bankIdx[j]
		switch {
		case best < 0 || p > pb:
			best, second, ps, pb = i, best, pb, p
		case second < 0 || p > ps:
			second, ps = i, p
		}
	}
	if best < 0 || DB(pb) < beaconMinDB || DB(pb)-DB(ps) < beaconMarginDB {
		return blockResult{idx: -1}
	}
	return blockResult{idx: best, power: pb}
}

// Heard is what the detector hears now (over its sliding window).
func (d *BeaconDetector) Heard() BeaconHeard {
	h := BeaconHeard{Phone: -1, Line: -1, LevelDB: -150, Blocks: d.filled}
	counts := make([]int, len(IDFreqs))
	powers := make([]float64, len(IDFreqs))
	for i := 0; i < d.filled; i++ {
		b := d.ring[i]
		if b.idx >= 0 {
			counts[b.idx]++
			powers[b.idx] += b.power
		}
	}
	p := argmax(counts, powers, -1)
	if p < 0 || counts[p] < beaconMinPhone {
		return h
	}
	h.Phone, h.LevelDB = p, DB(powers[p]/float64(counts[p]))
	if l := argmax(counts, powers, p); l >= 0 && counts[l] >= beaconMinLine {
		if line := mod(l-p-1, len(IDFreqs)); line < MaxLines {
			h.Line = line
		}
	}
	return h
}

// argmax returns the index with the highest count (ties: higher power), skipping skip.
func argmax(counts []int, powers []float64, skip int) int {
	best := -1
	for i, c := range counts {
		if i == skip || c == 0 {
			continue
		}
		if best < 0 || c > counts[best] || (c == counts[best] && powers[i] > powers[best]) {
			best = i
		}
	}
	return best
}

// Reset clears the window (e.g. after hold or a codec change).
func (d *BeaconDetector) Reset() { d.n, d.head, d.filled = 0, 0, 0 }
