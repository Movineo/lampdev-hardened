package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestRunPrintsUsage(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if err := run(nil, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout.String(), "payguard commands") ||
		!strings.Contains(stdout.String(), "payment timeline") {
		t.Fatalf("usage output = %q", stdout.String())
	}
}

func TestRunDemo(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if err := run([]string{"demo"}, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{
		"duplicate callbacks",
		"delayed callbacks",
		"missing callbacks",
		"out-of-order callbacks",
		"spoofed callbacks",
		"1037 followed by later success",
		"timeout limbo",
	} {
		if !strings.Contains(stdout.String(), "=== "+mode+" ===") {
			t.Fatalf("demo output missing %q", mode)
		}
	}
	if strings.Contains(stdout.String(), "254712345678") {
		t.Fatal("CLI demo output exposed raw MSISDN")
	}
}

func TestRunRejectsMissingPaymentArguments(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if err := run([]string{"payment", "timeline"}, &stdout, &stderr); err == nil {
		t.Fatal("missing payment ID unexpectedly succeeded")
	}
}

func TestIsHexTokenRequiresURLSafe256BitToken(t *testing.T) {
	if !isHexToken(strings.Repeat("a", 64)) {
		t.Fatal("valid 256-bit hex callback token rejected")
	}
	for _, token := range []string{
		strings.Repeat("a", 63),
		strings.Repeat("a", 64) + "a",
		strings.Repeat("g", 64),
	} {
		if isHexToken(token) {
			t.Fatalf("invalid callback token accepted: %q", token)
		}
	}
}
