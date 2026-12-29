package engine

import (
	"testing"

	"github.com/LidoCKT/Share-Renew/internal/provider"
)

func TestClampAndValidate(t *testing.T) {
	if got := ClampGigafileChunkMB(0); got != DefaultChunkMB {
		t.Fatalf("ClampGigafileChunkMB(0) = %d, want %d", got, DefaultChunkMB)
	}
	if got := ClampGigafileChunkMB(-5); got != DefaultChunkMB {
		t.Fatalf("ClampGigafileChunkMB(-5) = %d, want %d", got, DefaultChunkMB)
	}
	if got := ClampGigafileChunkMB(600); got != MaxChunkMB {
		t.Fatalf("ClampGigafileChunkMB(600) = %d, want %d", got, MaxChunkMB)
	}
	if got := ClampGigafileChunkMB(32); got != 32 {
		t.Fatalf("ClampGigafileChunkMB(32) = %d, want 32", got)
	}

	if got := ClampGigafileWorkers(0); got != DefaultWorkers {
		t.Fatalf("ClampGigafileWorkers(0) = %d, want %d", got, DefaultWorkers)
	}
	if got := ClampGigafileWorkers(99); got != MaxWorkers {
		t.Fatalf("ClampGigafileWorkers(99) = %d, want %d", got, MaxWorkers)
	}
	if got := ClampGigafileWorkers(4); got != 4 {
		t.Fatalf("ClampGigafileWorkers(4) = %d, want 4", got)
	}

	if err := ValidateChunkBytes(MinChunkBytes); err != nil {
		t.Fatalf("unexpected error for MinChunkBytes: %v", err)
	}
	if err := ValidateChunkBytes(MaxChunkBytes); err != nil {
		t.Fatalf("unexpected error for MaxChunkBytes: %v", err)
	}
	if err := ValidateChunkBytes(MinChunkBytes - 1); err == nil {
		t.Fatal("expected error below MinChunkBytes")
	}
	if err := ValidateChunkBytes(MaxChunkBytes + 1); err == nil {
		t.Fatal("expected error above MaxChunkBytes")
	}

	if err := ValidateWorkers(0); err != nil {
		t.Fatalf("unexpected error for 0 workers: %v", err)
	}
	if err := ValidateWorkers(MaxWorkers); err != nil {
		t.Fatalf("unexpected error for MaxWorkers: %v", err)
	}
	if err := ValidateWorkers(-1); err == nil {
		t.Fatal("expected error for negative workers")
	}
	if err := ValidateWorkers(MaxWorkers + 1); err == nil {
		t.Fatal("expected error above MaxWorkers")
	}

	for _, ok := range []string{"", MultiModeMatomete, MultiModeSeparate} {
		if err := ValidateMultiMode(ok); err != nil {
			t.Fatalf("ValidateMultiMode(%q) failed: %v", ok, err)
		}
	}
	if err := ValidateMultiMode("zip"); err == nil {
		t.Fatal("expected error for invalid multi mode")
	}
}

func TestResolveLifetimeAndApplyGigafileConfig(t *testing.T) {
	allowed := []int{3, 7, 30, 100}

	got, err := ResolveLifetime(allowed, 0, false, 100, true)
	if err != nil || got != 100 {
		t.Fatalf("unset = (%d, %v), want (100, nil)", got, err)
	}
	got, err = ResolveLifetime(allowed, 30, true, 100, true)
	if err != nil || got != 30 {
		t.Fatalf("valid strict = (%d, %v), want (30, nil)", got, err)
	}
	if _, err := ResolveLifetime(allowed, 14, true, 100, true); err == nil {
		t.Fatal("expected error for unsupported lifetime in strict mode")
	}
	got, err = ResolveLifetime(allowed, 14, true, 100, false)
	if err != nil || got != 100 {
		t.Fatalf("unsupported non-strict = (%d, %v), want (100, nil)", got, err)
	}
	// Explicit 0 is valid when 0 is in allowed (transfer.it account default).
	got, err = ResolveLifetime([]int{0, 7, 30, 90, 180, 365}, 0, true, 90, true)
	if err != nil || got != 0 {
		t.Fatalf("explicit 0 = (%d, %v), want (0, nil)", got, err)
	}

	var opts provider.UploadOptions
	chosen, err := ApplyGigafileConfig(&opts, provider.PlatformConfig{Server: "https://s.test", Lifetimes: allowed}, 0, false, true)
	if err != nil || chosen != 100 || opts.Server != "https://s.test" || opts.Lifetime != 100 {
		t.Fatalf("ApplyGigafileConfig = (%d, %v, %+v)", chosen, err, opts)
	}
}

func TestResolveMultiMode(t *testing.T) {
	if got := ResolveMultiMode(1, MultiModeSeparate); got != MultiModeMatomete {
		t.Fatalf("single file = %q, want matomete", got)
	}
	if got := ResolveMultiMode(3, MultiModeSeparate); got != MultiModeSeparate {
		t.Fatalf("multi separate = %q, want separate", got)
	}
	if got := ResolveMultiMode(3, ""); got != MultiModeMatomete {
		t.Fatalf("multi empty = %q, want matomete", got)
	}
}

func TestMergeTransferMetadataAndBuilders(t *testing.T) {
	src := &provider.SourceHandle{Title: "orig title", Message: "orig msg"}
	opts := NewUploadOptions(UploadTaskParams{
		MultiMode:   MultiModeMatomete,
		NewPassword: "npw",
		ChunkSize:   20 * 1024 * 1024,
		Workers:     4,
	})
	MergeTransferMetadata(&opts, src, "", "new msg")
	if opts.Title != "orig title" || opts.Message != "new msg" {
		t.Fatalf("unexpected merged metadata: %+v", opts)
	}
	MergeTransferMetadata(&opts, src, "new title", "")
	if opts.Title != "new title" || opts.Message != "orig msg" {
		t.Fatalf("unexpected merged metadata #2: %+v", opts)
	}

	fp := &fakeProvider{name: "p"}
	ro := NewRunOptions(RunParams{
		SrcProvider:   fp,
		Source:        src,
		TempDir:       "  /tmp/dir  ",
		UploadOptions: opts,
		Verify:        true,
	})
	if ro.DstProvider != fp || ro.TempBase != "/tmp/dir" || !ro.Verify {
		t.Fatalf("unexpected RunOptions: %+v", ro)
	}
}
