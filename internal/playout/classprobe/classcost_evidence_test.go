package classprobe

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/media/encode"
	"github.com/loomarr/loomarr/internal/playout/admission"
	"github.com/loomarr/loomarr/internal/playout/media"
)

func TestClassCosts_OlderEvidenceIsRemeasured(t *testing.T) {
	for name, version := range map[string]int{
		"progressive only, before the CPU-deinterlace graph": 1,
		"possibly read while the host was booting":           2,
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			now := time.Now().UTC()
			evidence := classCostEvidence{
				Version: version, Fingerprint: "fp", Encoder: encode.EncoderVideoToolbox, ObservedAt: now,
				Costs: []classCostCell{{Class: media.ClassSDR, Height: 1080, Speed: 20, CPUCores: 0.02}},
			}
			raw, err := json.Marshal(evidence)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, classCostEvidenceName), raw, 0o600); err != nil {
				t.Fatal(err)
			}
			if _, ok := LoadClassCosts(root, "fp", encode.EncoderVideoToolbox, now); ok {
				t.Fatalf("version %d costs were reused", version)
			}
		})
	}
}

func TestClassCosts_RoundTripKeyedToFingerprintAndEncoder(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 9, 26, 12, 0, 0, 0, time.UTC)
	m := MeasuredCosts{Encoder: encode.EncoderNVENC, SessionLimit: 12, ObservedAt: now, Costs: map[admission.CostKey]admission.ClassCost{
		{Class: media.ClassSDR, Height: 1080}: {Speed: 19.18, CPUCores: 0.026}, {Class: media.ClassHDR4K, Height: 720}: {Speed: 11, CPUCores: 0.14},
		{Class: media.ClassPremium4K, Height: 2160}: {Speed: 3.1, CPUCores: 0.19, ConservativeCPU: true}, // admitted only on this cell
	}}
	if err := StoreClassCosts(root, "fp", m); err != nil {
		t.Fatal(err)
	}
	got, ok := LoadClassCosts(root, "fp", encode.EncoderNVENC, now.Add(time.Hour))
	if !ok || got.SessionLimit != 12 || got.Costs[admission.CostKey{Class: media.ClassSDR, Height: 1080}] != m.Costs[admission.CostKey{Class: media.ClassSDR, Height: 1080}] ||
		got.Costs[admission.CostKey{Class: media.ClassPremium4K, Height: 2160}] != m.Costs[admission.CostKey{Class: media.ClassPremium4K, Height: 2160}] ||
		len(got.Costs) != 3 {
		t.Fatalf("round trip = %+v, %v", got, ok)
	}
	for name, load := range map[string]func() bool{
		"other fingerprint": func() bool { _, ok := LoadClassCosts(root, "fp2", encode.EncoderNVENC, now); return ok },
		"other encoder":     func() bool { _, ok := LoadClassCosts(root, "fp", encode.EncoderVAAPI, now); return ok },
		"stale": func() bool {
			_, ok := LoadClassCosts(root, "fp", encode.EncoderNVENC, now.Add(8*24*time.Hour))
			return ok
		},
	} {
		if load() {
			t.Errorf("%s: stored costs were reused", name)
		}
	}
}
