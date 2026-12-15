package rules

import (
	"testing"
	"time"
)

func at(h, m int) time.Time { return time.Date(2026, 12, 15, h, m, 0, 0, time.Local) }

func TestWindow(t *testing.T) {
	cases := []struct {
		s, e string
		h, m int
		want bool
	}{
		{"22:00", "07:00", 23, 0, true},
		{"22:00", "07:00", 6, 59, true},
		{"22:00", "07:00", 7, 0, false},
		{"22:00", "07:00", 12, 0, false},
		{"09:00", "17:00", 9, 0, true},
		{"09:00", "17:00", 17, 0, false},
		{"00:00", "00:00", 13, 37, true},
	}
	for _, c := range cases {
		got, err := InWindow(c.s, c.e, at(c.h, c.m))
		if err != nil || got != c.want {
			t.Errorf("%s-%s at %02d:%02d = %v, %v; want %v", c.s, c.e, c.h, c.m, got, err, c.want)
		}
	}
	if _, err := InWindow("25:00", "07:00", at(1, 0)); err == nil {
		t.Error("expected bad time error")
	}
}

func TestAllowed(t *testing.T) {
	r := Rules{ScheduleOn: true, Start: "22:00", End: "07:00", PauseOnBattery: true, IdleOnly: true, IdleMinutes: 5}
	if ok, why := Allowed(r, Machine{IdleSecs: 600}, at(23, 0)); !ok {
		t.Fatalf("should mine: %s", why)
	}
	if ok, why := Allowed(r, Machine{IdleSecs: 600}, at(12, 0)); ok || why == "" {
		t.Fatal("should be outside hours")
	}
	if ok, _ := Allowed(r, Machine{OnBattery: true, IdleSecs: 600}, at(23, 0)); ok {
		t.Fatal("should pause on battery")
	}
	if ok, _ := Allowed(r, Machine{IdleSecs: 30}, at(23, 0)); ok {
		t.Fatal("should pause while in use")
	}
	if ok, _ := Allowed(r, Machine{IdleSecs: -1}, at(23, 0)); !ok {
		t.Fatal("unknown idle should not block")
	}
	if ok, _ := Allowed(Rules{}, Machine{OnBattery: true, IdleSecs: 0}, at(12, 0)); !ok {
		t.Fatal("zero rules always mine")
	}
}

func TestValidate(t *testing.T) {
	if (Rules{ScheduleOn: true, Start: "9pm", End: "07:00"}).Validate() == nil {
		t.Error("bad start accepted")
	}
	if (Rules{IdleOnly: true}).Validate() == nil {
		t.Error("idle 0 minutes accepted")
	}
	if err := (Rules{ScheduleOn: true, Start: "22:00", End: "07:00", IdleOnly: true, IdleMinutes: 5}).Validate(); err != nil {
		t.Error(err)
	}
}
