package snapshotcontract

import "testing"

func TestValidFeedStatus(t *testing.T) {
	for _, s := range append(append([]string{}, FeedStatuses...), LegacyFeedStatusFailing) {
		if !ValidFeedStatus(s) {
			t.Errorf("ValidFeedStatus(%q) = false, want true", s)
		}
	}
	for _, s := range []string{"", "weird", "OK", "failed"} {
		if ValidFeedStatus(s) {
			t.Errorf("ValidFeedStatus(%q) = true, want false", s)
		}
	}
}
