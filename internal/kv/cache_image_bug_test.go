package kv

import (
	"testing"

	"github.com/anemos-labs/sleipnir/internal/core"
)

// TestGuardWithImages reproduces the reported cache bug: after an image enters
// the conversation the harness reports a cache miss with no drift.
func TestGuardWithImages(t *testing.T) {
	est := core.NewBytesEstimator()
	guard := &Guard{}

	p1 := &core.Prompt{
		Model:    "test-model",
		Messages: []core.Message{{Role: core.RoleUser, Blocks: []core.Block{core.Text("hello")}}},
	}
	guard.Observe(&Rendered{Prompt: p1}, 0, est)

	// Request 2: the same prefix plus a user turn that carries an image.
	p2 := &core.Prompt{
		Model: "test-model",
		Messages: []core.Message{
			{Role: core.RoleUser, Blocks: []core.Block{core.Text("hello")}},
			{Role: core.RoleUser, Blocks: []core.Block{
				{Kind: core.BlockImage, MediaType: "image/png", MediaRef: "abc123hash"},
				core.Text("look at this"),
			}},
		},
	}
	check2 := guard.Observe(&Rendered{Prompt: p2}, 0, est)
	t.Logf("req2 (image added): Shared=%d Readable=%d Total=%d Drift=%v",
		check2.SharedBlocks, check2.ReadableTokens, check2.TotalTokens, check2.Drift)

	// Request 3: identical to request 2 (the steady state with an image).
	check3 := guard.Observe(&Rendered{Prompt: p2}, 0, est)
	t.Logf("req3 (same as 2): Shared=%d Readable=%d Total=%d Drift=%v",
		check3.SharedBlocks, check3.ReadableTokens, check3.TotalTokens, check3.Drift)

	// What the estimator counts for the whole prompt, and what the image
	// contributes. If the image's bytes are not counted by SentBlockTokens,
	// estAll will not grow when the image is added.
	estAll := PromptTokens(p2, est)
	imgTok := PromptImageTokens(p2)
	t.Logf("PromptTokens=%d, PromptImageTokens=%d", estAll, imgTok)

	if imgTok == 0 {
		t.Errorf("PromptImageTokens returned 0 for a prompt with an image")
	}
	if estAll < imgTok {
		t.Errorf("PromptTokens (%d) does not cover the image's estimated tokens (%d)", estAll, imgTok)
	}
}

// TestImageEstimateGap quantifies the gap between what the estimator counts
// for an image block and what the provider bills for its data URL.
func TestImageEstimateGap(t *testing.T) {
	est := core.NewBytesEstimator()

	// A 100 KiB image becomes a data URL of roughly 137 KiB (base64 adds 4/3).
	// The provider bills it by actual dimensions (e.g. 1500 tokens for a large
	// screenshot). The estimator counts the data URL's bytes.
	dataURL := "data:image/png;base64," + string(make([]byte, 137*1024))

	imgBlock := core.Block{Kind: core.BlockImage, MediaType: "image/png", MediaRef: dataURL}
	counted := SentBlockTokens(imgBlock, est)

	// What the estimator would say about those bytes if they were text:
	textCounted := est.Tokens(dataURL)

	t.Logf("SentBlockTokens(image with %d-byte data URL)=%d", len(dataURL), counted)
	t.Logf("est.Tokens(same bytes as text)=%d", textCounted)
	t.Logf("ImageTokens constant=%d", ImageTokens)

	// The gap: the estimator is calibrated on text bytes, but an image block
	// returns the fixed constant. If the provider bills more than the constant,
	// the scale (totalIn/estAll) is wrong and expected is wrong.
	if counted == ImageTokens {
		t.Logf("CONFIRMED: image blocks are counted at the fixed constant (%d), not their data URL bytes (%d)",
			counted, textCounted)
	}
}

// TestScaleDistortion simulates what request.go does: the scale is
// totalIn/estAll, and expected = ReadableTokens * scale. With images the
// provider bills far more than estAll counts, so the scale inflates and
// expected becomes huge, making every request look like a massive miss.
func TestScaleDistortion(t *testing.T) {
	est := core.NewBytesEstimator()
	guard := &Guard{}

	// Build a prompt with a text prefix and one image (data URL of 137 KiB).
	dataURL := "data:image/png;base64," + string(make([]byte, 137*1024))
	prefix := ""
	for i := 0; i < 500; i++ {
		prefix += "This is a line of conversation history that the model has already seen. "
	}
	p := &core.Prompt{
		Model: "test-model",
		Messages: []core.Message{
			{Role: core.RoleUser, Blocks: []core.Block{core.Text(prefix)}},
			{Role: core.RoleUser, Blocks: []core.Block{
				{Kind: core.BlockImage, MediaType: "image/png", MediaRef: dataURL},
				core.Text("describe this"),
			}},
		},
	}
	r := &Rendered{Prompt: p}

	// First request: establishes the guard baseline.
	guard.Observe(r, 0, est)

	// Second request: same prompt (steady state).
	check := guard.Observe(r, 0, est)
	estAll := PromptTokens(p, est)

	// Simulate the provider's report. A 137 KiB PNG screenshot is billed by
	// Anthropic at roughly 1600 tokens (by dimensions). The text prefix is
	// ~37500 bytes; at 3.6 bytes/token that is ~10400 tokens. So totalIn is
	// roughly 10400 + 1600 = 12000.
	totalIn := 12000

	// The agent's calibration: text := totalIn - PromptImageTokens.
	// PromptImageTokens counts 1500 (the constant), so text = 10500.
	// The estimator's bytes for the text part are ~37500 (the prefix) plus
	// framing. The calibration ratio becomes 37500/10500 = 3.57, close to
	// the default. So far so good.
	imgTok := PromptImageTokens(p)
	text := totalIn - imgTok
	t.Logf("totalIn=%d, PromptImageTokens=%d, text=%d, estAll=%d", totalIn, imgTok, text, estAll)

	// The scale: totalIn / estAll. estAll counts the image at 1500, so
	// estAll = 10400 + 1500 + framing = ~12000. Scale = 12000/12000 = 1.0.
	// But the provider actually bills the image at 1600, not 1500. The
	// provider's totalIn includes 1600 for the image, but estAll only
	// counted 1500. So the scale is slightly off.
	//
	// The real problem: if the provider bills the image at, say, 800 tokens
	// (a small image), then totalIn = 10400 + 800 = 11200. The estimator's
	// text calibration: text = 11200 - 1500 = 9700. But the text is really
	// 10400 tokens. The calibration is wrong: it thinks the ratio is
	// 37500/9700 = 3.87 instead of 37500/10400 = 3.6. This makes the
	// estimator overestimate future text, which inflates estAll, which
	// deflates the scale, which deflates expected.
	//
	// Conversely, if the provider bills the image at 3000 tokens (a huge
	// image), totalIn = 13400. text = 13400 - 1500 = 11900. The calibration
	// ratio is 37500/11900 = 3.15, underestimating the bytes-per-token ratio.
	// This makes the estimator underestimate future text, deflating estAll,
	// inflating the scale, inflating expected, making the miss look huge.

	// The concrete distortion: expected = ReadableTokens * scale.
	scale := float64(totalIn) / float64(estAll)
	expected := int(float64(check.ReadableTokens) * scale)
	t.Logf("ReadableTokens=%d, scale=%.2f, expected=%d", check.ReadableTokens, scale, expected)

	// If the image's real cost differs from ImageTokens, the scale is wrong
	// by the ratio of the difference. For a 1500-token constant vs an 800-token
	// real image, the distortion is (1500-800)/12000 = 5.8%. For a 3000-token
	// real image, it is (3000-1500)/12000 = 12.5%. These are small.
	//
	// The BIGGER problem is when the image is a large fraction of the prompt.
	// If the prompt is mostly images (say 5 images at 1500 each = 7500 tokens)
	// and the text is only 2000 tokens, then:
	// - estAll = 2000 + 7500 = 9500
	// - totalIn = 2000 + 5*realImageTokens
	// - If realImageTokens = 800 each: totalIn = 2000 + 4000 = 6000
	//   - scale = 6000/9500 = 0.63
	//   - expected = ReadableTokens * 0.63
	//   - But ReadableTokens already includes the image tokens at 1500 each
	//   - So expected is 63% of what it should be
	// - If realImageTokens = 3000 each: totalIn = 2000 + 15000 = 17000
	//   - scale = 17000/9500 = 1.79
	//   - expected = ReadableTokens * 1.79
	//   - expected is 79% more than it should be
	//
	// In both cases the miss calculation is wrong, but the direction depends
	// on whether the provider bills more or less than ImageTokens per image.

	// The calibration guard (text > totalIn/4) is meant to prevent this, but
	// it only prevents calibration, not the scale distortion. The scale is
	// computed fresh every request from the current totalIn and estAll.
	t.Logf("Calibration guard: text=%d, totalIn/4=%d, calibrates=%v",
		text, totalIn/4, text > totalIn/4)
}
