package handlers

import (
	"strings"
	"testing"

	"github.com/httpsms/telegram-bot/internal/services"
)

func TestTargetNamesIsBounded(t *testing.T) {
	targets := []services.PromotionTarget{
		{Name: "A"}, {Name: "B"}, {Name: "C"}, {Name: "D"}, {Name: "E"}, {Name: "F"},
	}
	got := targetNames(targets)
	if !strings.Contains(got, "and 2 more") {
		t.Fatalf("long request should be summarised, got %q", got)
	}
	if strings.Count(got, ",") != 4 {
		t.Fatalf("only four names should be listed, got %q", got)
	}
	if targetNames(nil) != "" {
		t.Fatal("empty target list must render empty")
	}
}
