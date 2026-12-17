package proxy

import "testing"

func TestThinkExtractorStream(t *testing.T) {
	te := &thinkExtractor{}

	// 1. Regular text before think
	vis, rsn := te.splitStreamChunk("Hello! ")
	if vis != "Hello! " || rsn != "" {
		t.Fatalf("unexpected chunk: vis=%q, rsn=%q", vis, rsn)
	}

	// 2. Start of think block
	vis, rsn = te.splitStreamChunk("<think>Let me ponder ")
	if vis != "" || rsn != "Let me ponder " {
		t.Fatalf("unexpected chunk: vis=%q, rsn=%q", vis, rsn)
	}

	// 3. Middle of think block
	vis, rsn = te.splitStreamChunk("this problem carefully.")
	if vis != "" || rsn != "this problem carefully." {
		t.Fatalf("unexpected chunk: vis=%q, rsn=%q", vis, rsn)
	}

	// 4. End of think block and visible answer
	vis, rsn = te.splitStreamChunk("</think>Here is the solution.")
	if vis != "Here is the solution." || rsn != "" {
		t.Fatalf("unexpected chunk: vis=%q, rsn=%q", vis, rsn)
	}
}

func TestSplitFullText(t *testing.T) {
	raw := "<think>Step 1: calculate 2+2.\nStep 2: result is 4.</think>The answer is 4."
	vis, rsn := splitFullText(raw)

	if vis != "The answer is 4." {
		t.Fatalf("expected visible 'The answer is 4.', got %q", vis)
	}
	if rsn != "Step 1: calculate 2+2.\nStep 2: result is 4." {
		t.Fatalf("expected reasoning, got %q", rsn)
	}

	noThink := "Just plain text without thoughts."
	vis2, rsn2 := splitFullText(noThink)
	if vis2 != noThink || rsn2 != "" {
		t.Fatalf("unexpected split: vis=%q, rsn=%q", vis2, rsn2)
	}
}
