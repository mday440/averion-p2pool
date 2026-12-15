package worker

import (
	"testing"

	"github.com/mday440/averion-p2pool/internal/config"
	"github.com/mday440/averion-p2pool/internal/rules"
)

func TestRulesStopMining(t *testing.T) {
	t.Setenv("AVERION_P2POOL_HOME", t.TempDir())
	store, err := config.Open()
	if err != nil {
		t.Fatal(err)
	}
	a, err := New(store)
	if err != nil {
		t.Fatal(err)
	}
	a.hostMine = true
	a.policy = rules.Rules{PauseOnBattery: true, IdleOnly: true, IdleMinutes: 5}
	a.installing = true // keep apply from launching XMRig in this test

	cases := []struct {
		battery bool
		idle    int
		want    string
	}{
		{true, 9999, "on battery power"},
		{false, 10, "someone is using this computer"},
		{false, 600, ""},
	}
	for _, c := range cases {
		Probe = func() (bool, int) { return c.battery, c.idle }
		a.apply()
		if got := a.Status().Waiting; got != c.want {
			t.Errorf("battery=%v idle=%d: waiting %q, want %q", c.battery, c.idle, got, c.want)
		}
	}
	a.SetPaused(true)
	if got := a.Status().Waiting; got != "paused on this computer" {
		t.Errorf("local pause: %q", got)
	}
}
