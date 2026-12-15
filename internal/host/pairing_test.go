package host

import "testing"

func TestPairing(t *testing.T) {
	var p pairing
	code, _ := p.New()
	if len(code) != 12 || code[:3] != "AV-" {
		t.Fatalf("bad format %q", code)
	}
	if !p.Check(code) {
		t.Fatal("exact code rejected")
	}
	loose := code[3:7] + " " + code[8:]
	if !p.Check(loose) {
		t.Fatal("code without prefix rejected")
	}
	for i := 0; i < maxBadAttempts; i++ {
		p.Check("AV-AAAA-AAAA")
	}
	if p.Check(code) {
		t.Fatal("code should be thrown away after too many bad guesses")
	}
}

func TestNormalize(t *testing.T) {
	for in, want := range map[string]string{
		"AV-7K3Q-M9TX": "7K3QM9TX",
		"av 7k3q m9tx": "7K3QM9TX",
		"7K3QM9TX":     "7K3QM9TX",
	} {
		if got := Normalize(in); got != want {
			t.Errorf("Normalize(%q) = %q", in, got)
		}
	}
}
