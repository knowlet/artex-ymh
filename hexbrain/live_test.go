package hexbrain

import (
	"context"
	"os"
	"testing"
)

// TestLiveOpenEndpoint hits the real site. It is skipped unless HEXBRAIN_LIVE
// is set, so the normal test run stays offline.
func TestLiveOpenEndpoint(t *testing.T) {
	if os.Getenv("HEXBRAIN_LIVE") == "" {
		t.Skip("set HEXBRAIN_LIVE=1 to call hexbrainai.com")
	}
	c := New("")
	rep, err := c.Report(context.Background(), 341876)
	if err != nil {
		t.Fatalf("Report: %v", err)
	}
	if rep.ID != 341876 || rep.Title == "" || rep.Writeup == "" {
		t.Fatalf("report = %+v", rep)
	}
	t.Logf("report %d: %s (program %s, %d chars of write-up)", rep.ID, rep.Title, rep.Program, len(rep.Writeup))
	feed, err := c.Feed(context.Background(), "", "")
	if err != nil {
		t.Fatalf("Feed: %v", err)
	}
	if len(feed) == 0 {
		t.Fatal("empty feed")
	}
}
