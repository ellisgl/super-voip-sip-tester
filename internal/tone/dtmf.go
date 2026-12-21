package tone

import (
	"math"
	"strings"
)

// In-band DTMF (ITU-T Q.23/Q.24): each key is one low-group plus one high-group tone.
var (
	dtmfLow  = [4]float64{697, 770, 852, 941}
	dtmfHigh = [4]float64{1209, 1336, 1477, 1633}
)

const dtmfKeys = "123A456B789C*0#D"

// DTMFFreqs returns the two tones of a key (0-9, *, #, A-D).
func DTMFFreqs(key rune) (lo, hi float64, ok bool) {
	i := strings.IndexRune(dtmfKeys, key)
	if i < 0 {
		return 0, 0, false
	}
	return dtmfLow[i/4], dtmfHigh[i%4], true
}

// DTMFGen renders keys as tone bursts: DTMFToneMS of the key, then DTMFGapMS of silence.
type DTMFGen struct {
	Rate      float64
	Amplitude float64 // per tone, 0..1 of full scale
	key       rune
	pos, len  int
	pl, ph    float64 // phases
}

// DTMF timing for generated keys.
const (
	DTMFToneMS = 100
	DTMFGapMS  = 60
)

// Start begins a key; Fill then renders it until Done.
func (g *DTMFGen) Start(key rune) bool {
	if _, _, ok := DTMFFreqs(key); !ok {
		return false
	}
	g.key, g.pos, g.len = key, 0, int(g.Rate)*(DTMFToneMS+DTMFGapMS)/1000
	return true
}

// Done reports whether every key has been played.
func (g *DTMFGen) Done() bool { return g.pos >= g.len }

// Fill writes the next samples (tones and gaps) into pcm.
func (g *DTMFGen) Fill(pcm []int16) {
	lo, hi, _ := DTMFFreqs(g.key)
	tone := int(g.Rate) * DTMFToneMS / 1000
	amp := g.Amplitude * 32767
	for i := range pcm {
		if g.pos >= tone {
			pcm[i] = 0
		} else {
			pcm[i] = int16(amp * (math.Sin(g.pl) + math.Sin(g.ph)))
			g.pl += 2 * math.Pi * lo / g.Rate
			g.ph += 2 * math.Pi * hi / g.Rate
		}
		g.pos++
	}
}

// DTMFDetector finds in-band DTMF keys in 25 ms blocks. A key counts when the same key
// is clean in two blocks in a row; it must then go away before it can count again.
type DTMFDetector struct {
	Rate    float64
	OnKey   func(rune)
	block   []int16
	n       int
	cand    rune // key seen in the previous block (0: none)
	emitted rune // key last reported and still present (0: re-armed)
	quiet   int  // blocks without the emitted key

	bank     *goertzelBank // dtmfLow then dtmfHigh, built for bankRate
	bankRate float64
	pow      [8]float64
}

// NewDTMFDetector makes an in-band DTMF detector at rate Hz; onKey gets each key once.
func NewDTMFDetector(rate float64, onKey func(rune)) *DTMFDetector {
	return &DTMFDetector{Rate: rate, OnKey: onKey, block: make([]int16, int(rate)/40)}
}

const (
	dtmfMinDB   = -30.0 // each tone
	dtmfGroupDB = 6.0   // over the other tones of its group
	dtmfTwistDB = 8.0   // max level difference between the two tones
	dtmfPurity  = 0.6   // share of the block's power in the two tones
)

// Write feeds received audio to the detector.
func (d *DTMFDetector) Write(pcm []int16) {
	for len(pcm) > 0 {
		c := copy(d.block[d.n:], pcm)
		d.n += c
		pcm = pcm[c:]
		if d.n < len(d.block) {
			continue
		}
		d.n = 0
		d.step(d.classify())
	}
}

func (d *DTMFDetector) step(k rune) {
	if d.emitted != 0 {
		if k == d.emitted {
			d.quiet = 0
			return
		}
		if d.quiet++; d.quiet < 2 {
			return
		}
		d.emitted = 0
	}
	if k != 0 && k == d.cand {
		d.emitted, d.quiet, d.cand = k, 0, 0
		if d.OnKey != nil {
			d.OnKey(k)
		}
		return
	}
	d.cand = k
}

func (d *DTMFDetector) classify() rune {
	if d.bank == nil || d.bankRate != d.Rate {
		d.bank, d.bankRate = newGoertzelBank(append(dtmfLow[:], dtmfHigh[:]...), d.Rate), d.Rate
	}
	d.bank.powers(d.block, d.pow[:])
	li, lp, lnext := strongest(d.pow[:4])
	hi, hp, hnext := strongest(d.pow[4:])
	ldb, hdb := DB(lp), DB(hp)
	if ldb < dtmfMinDB || hdb < dtmfMinDB {
		return 0
	}
	if ldb-DB(lnext) < dtmfGroupDB || hdb-DB(hnext) < dtmfGroupDB || math.Abs(ldb-hdb) > dtmfTwistDB {
		return 0
	}
	// Total power on the same scale as Power (a full-scale sine is 1).
	var ms float64
	for _, v := range d.block {
		f := float64(v) / 32768
		ms += f * f
	}
	total := 2 * ms / float64(len(d.block))
	if total <= 0 || (lp+hp)/total < dtmfPurity {
		return 0
	}
	return rune(dtmfKeys[li*4+hi])
}

// strongest returns the index and power of the largest of powers, and the runner-up's power.
func strongest(powers []float64) (idx int, best, next float64) {
	for i, p := range powers {
		if p > best {
			idx, best, next = i, p, best
		} else if p > next {
			next = p
		}
	}
	return idx, best, next
}
