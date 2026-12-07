package main

import "testing"

func TestStartupRejectsUnsafeConfiguration(t *testing.T) {
	t.Setenv("MIDJOURNEY_TOS_ACK", "")
	if run() == nil {
		t.Fatal("missing acknowledgment accepted")
	}
	t.Setenv("MIDJOURNEY_TOS_ACK", "true")
	t.Setenv("MIDJOURNEY_MAX_ACTIVE_SLOTS", "7")
	if run() == nil {
		t.Fatal("slot cap ignored")
	}
	t.Setenv("MIDJOURNEY_MAX_ACTIVE_SLOTS", "4")
	t.Setenv("MIDJOURNEY_INTERNAL_TOKEN", "same")
	t.Setenv("MIDJOURNEY_MANAGEMENT_TOKEN", "same")
	t.Setenv("STATION_APP_MIDJOURNEY_TOKEN", "same")
	if run() == nil {
		t.Fatal("shared credentials accepted")
	}
}
