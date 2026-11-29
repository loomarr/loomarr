// Package visiongrounding is the vocabulary both frame-reading tiers share (§10 V44): the prompt a
// multimodal model is asked, the raw answer it returns, and the grounding pass that keeps only what
// the frames support. The `vision` rung and the split look read frames through this one
// implementation, so a clip's tags and a segment's tags obey the same rule.
package visiongrounding

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/loomarr/loomarr/internal/filler/taxonomy"
)

// PromptVersion is the semantic identity of the clip `vision` prompt.
const PromptVersion = "filler-vision-grounding-v3"

// SplitPromptVersion is the semantic identity of the split look's prompt.
const SplitPromptVersion = "filler-split-vision-grounding-v5"

// Grounded is a grounded vision classification for one clip — the fields ApplyClipVision writes.
type Grounded struct {
	Brand       string
	Tags        []string
	Category    string
	Era         int
	VisibleText string
	// EstimatedDecade is the model's high-confidence decade estimate, 0 when it has none or a
	// year was read literally.
	EstimatedDecade int
}

// Output is the model's raw multimodal answer (untrusted — grounded before use).
type Output struct {
	// VisibleText is the on-screen text the model says it can literally SEE — a logo, a product
	// name, a year burned into the frame. It is BOTH persisted (the auditable record of what
	// vision read) AND the grounding signal every other field here is checked against.
	VisibleText string `json:"visibleText"`
	// ProposedTitle is requested only by split grounding. It remains untrusted until the exact
	// segment's VisibleText grounds its identifying phrase.
	ProposedTitle string   `json:"proposedTitle"`
	Brand         string   `json:"brand"`
	Tags          []string `json:"tags"`
	// Category accepts the retired one-value answer shape so an older configured model response
	// degrades safely during upgrade. New prompts request Tags and all values still resolve through
	// the live forest.
	Category string `json:"category"`
	Era      int    `json:"era"`
	// EraDecade and EraConfidence are the model's estimate of the era from picture and sound. They
	// are kept only at high confidence (#3838 decision 7), and only as an estimate.
	EraDecade     int    `json:"eraDecade"`
	EraConfidence string `json:"eraConfidence"`
	// Role is a per-segment semantic judgement used only by the source-structure reducer. It is
	// not taxonomy and never changes the grounding rules above.
	Role       string `json:"role"`
	RoleReason string `json:"roleReason"`
	// Whole is the split look's judgement of the whole cut (#4409); requested only at split time.
	Whole       string `json:"whole"`
	WholeReason string `json:"wholeReason"`
}

// UnmarshalJSON salvages independently valid fields from a model answer. Vision models
// occasionally use a numeric sentinel for one optional string field (measured live:
// `category: 0`); the default decoder rejected the whole object and discarded valid visible text
// beside it. Dropping only the malformed field is the safe direction because Ground still applies
// every evidence and taxonomy constraint afterwards.
func (v *Output) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	if fields == nil {
		return fmt.Errorf("vision output must be a JSON object")
	}
	v.VisibleText = decodeVisionString(fields["visibleText"])
	v.ProposedTitle = decodeVisionString(fields["proposedTitle"])
	v.Brand = decodeVisionString(fields["brand"])
	v.Tags = decodeVisionStrings(fields["tags"])
	v.Category = decodeVisionString(fields["category"])
	v.Era = decodeVisionInt(fields["era"])
	v.EraDecade = decodeVisionInt(fields["eraDecade"])
	v.EraConfidence = strings.ToLower(strings.TrimSpace(decodeVisionString(fields["eraConfidence"])))
	v.Role = decodeVisionString(fields["role"])
	v.RoleReason = decodeVisionString(fields["roleReason"])
	v.Whole = decodeVisionString(fields["whole"])
	v.WholeReason = decodeVisionString(fields["wholeReason"])
	return nil
}

func decodeVisionStrings(raw json.RawMessage) []string {
	var values []string
	if len(raw) == 0 || json.Unmarshal(raw, &values) != nil {
		return nil
	}
	return values
}

func decodeVisionString(raw json.RawMessage) string {
	var value string
	if len(raw) == 0 || json.Unmarshal(raw, &value) != nil {
		return ""
	}
	return value
}

func decodeVisionInt(raw json.RawMessage) int {
	var value int
	if len(raw) == 0 {
		return 0
	}
	if err := json.Unmarshal(raw, &value); err == nil {
		return value
	}
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return 0
	}
	value, _ = strconv.Atoi(strings.TrimSpace(text))
	return value
}

// Ground is the grounding pass for the vision tier: the same rule the text tagger applies (a brand
// or year must appear in the signals it was read from), but the signal a tag must appear in is the
// model's OWN visibleText rather than the clip's text signals (§10 V44).
//
// ⚠ **This is the era rule generalised to pixels, and it must not be weakened.** A vision model
// that reports {brand:"Coca-Cola"} with a visibleText that never spells "Coca-Cola" has INFERRED
// the brand from the imagery — the exact confidently-wrong metadata §8 keeps out — so the brand is
// dropped. A brand/category/era survives ONLY when it appears literally in the visibleText the
// model claims to have read. The asymmetry is safe the same way it is for text: dropping a true
// positive leaves the clip untagged for a later pass or a human, while accepting a fabrication
// corrupts matching silently.
//
// VisibleText itself is NOT grounded against anything — it IS the ground truth here, the record of
// what the pass read off the frame, kept verbatim so a reviewer can see WHY a tag was (or was not)
// grounded.
func Ground(out Output, forest *taxonomy.Forest) Grounded {
	var v Grounded
	v.VisibleText = strings.TrimSpace(out.VisibleText)
	haystack := strings.ToLower(v.VisibleText)

	// BRAND — case-insensitive, since a logo has a case a year does not. There is deliberately no
	// SuggestedBrand: an ungrounded advertiser is a guess, not a question worth a human.
	if brand := strings.TrimSpace(out.Brand); brand != "" &&
		strings.Contains(haystack, strings.ToLower(brand)) {
		v.Brand = brand
	}
	// ERA — a plausible year that ALSO appears literally in the visibleText. A "1987" read off a
	// corner grounds the era; an ungrounded vision year is dropped. A decade the model judges from
	// the picture is a separate, estimated claim, kept below.
	if out.Era >= 1930 && out.Era <= 2035 && strings.Contains(v.VisibleText, strconv.Itoa(out.Era)) {
		v.Era = out.Era
	}
	// ERA ESTIMATE (#3838 decision 7) — relaxed, because an era is flavour rather than safety: a
	// decade the model judges from picture and sound is kept at high confidence, as the decade's
	// first year, when no year was read literally. It is stored as an estimate, so literal
	// evidence replaces it.
	if v.Era == 0 && out.EraConfidence == "high" && out.EraDecade >= 1930 && out.EraDecade <= 2035 {
		v.EstimatedDecade = out.EraDecade / 10 * 10
	}
	// TAGS — TAXONOMY-grounded (§10 V45a). Deliberately NOT required to appear in visibleText.
	//
	// ⚠ **It does not have to appear on the frame (V54b).** The brand/era rule — the claim must be
	// visible in `visibleText` — does not fit a field that makes a different kind of claim. A brand
	// or a year is a specific FACT, and asserting one the frame does not show is fabrication that is
	// wrong in a checkable way. A category is a JUDGEMENT ABOUT IMAGERY — calling a toy advert
	// `toys` because it shows toys is the reason a vision tier exists, and demanding the genre be
	// printed on screen does not make the judgement honest, only rare.
	//
	// Requiring the word on the frame would drop a correct `psa` against visibleText
	// "WAGA-5/Fox Commercial Breaks (2/5/1995)", while `era` still grounds from the same string
	// because "1995" is in it.
	//
	// ⚠ The TAXONOMY is what keeps this grounded rather than open: an unresolvable category is
	// still dropped, so the vocabulary is the constraint. Resolution still maps `burgers`→`fast_food`.
	if forest != nil {
		rawTags := append([]string(nil), out.Tags...)
		if out.Category != "" {
			rawTags = append(rawTags, out.Category)
		}
		for _, raw := range rawTags {
			if slug, ok := forest.Resolve(raw); ok {
				v.Tags = taxonomy.UnionLeaves(v.Tags, []string{slug})
			}
		}
		v.Category = forest.PrimaryProductLeaf(v.Tags)
	}
	return v
}

// Prompt asks the multimodal model for exactly the fields Ground will check, and tells it the
// grounding rule in the same words the text tagger's prompt uses. The model returning a value it
// did not read is not an error we can prevent at the prompt — it is why Ground exists — but asking
// for the honest answer costs nothing and reduces the drop rate.
func Prompt(forest *taxonomy.Forest) string {
	return promptFor(forest, false)
}

// SplitPrompt is Prompt plus the split look's proposed title and whole-cut judgement.
func SplitPrompt(forest *taxonomy.Forest) string {
	return promptFor(forest, true)
}

func promptFor(forest *taxonomy.Forest, includeTitle bool) string {
	vocab := "(no taxonomy vocabulary is configured)"
	if forest != nil {
		vocab = forest.Vocab()
	}
	titleField := ""
	titleRule := ""
	if includeTitle {
		// The split look also judges the cut as a whole (#4409): the frames run in order from the
		// cut's start to its end, and black and silence cannot see where one spot ends.
		titleField = `,"proposedTitle":"<short, friendly clip title grounded in visibleText; empty if none>","whole":"<one|part|several|unsure>","wholeReason":"<brief visual evidence for that answer>"`
		titleRule = " Give proposedTitle only when its identifying product, brand, programme, or subject is literally present in visibleText; a generic label such as commercial is not a title." +
			" The frames are in order from the start of the segment to its end. Answer whole with one when they show a single complete spot, one advertiser and one message, that begins and ends inside the segment; part when it looks like only the start, middle or end of a spot, such as no closing card or slate where one would be; several when the frames show more than one spot, such as a change of advertiser, product, setting or style partway through; unsure when you cannot tell. Answer unsure rather than guess."
	}
	return fmt.Sprintf(`You are shown a few still frames from one candidate segment in a recording. It may be a commercial, promo, bumper, station ID, PSA, trailer, programme material, other non-filler, ambiguous, or materially unusable.
First read any TEXT visible in the frames — a logo, a product name, a slogan, a year.
Return ONLY this JSON, no prose:
{"visibleText":"<the on-screen text you can read, verbatim; empty if none>"%s,"brand":"<advertiser name or empty>","era":<4-digit year visible in a frame, or 0>,"eraDecade":<the decade you judge the picture and sound to be from, such as 1990, or 0>,"eraConfidence":"<high only when you are sure of that decade, otherwise low>","tags":["<zero or more taxonomy slugs>"],"role":"<commercial|promo|bumper|station_id|psa|trailer|programme_fragment|non_filler|ambiguous|unusable>","roleReason":"<brief visual evidence for that role>"}
Rules: put in visibleText only text you can actually READ in the frames; give brand ONLY when the advertiser's name is among that visible text — never guess it from the imagery or the products; give era ONLY when a 4-digit year is visible in a frame, use 0 otherwise; give eraDecade from the picture and sound (film stock, colour, style, music) and mark eraConfidence high only when you are sure, low when you are guessing;%s choose tags only from the live vocabulary below. Vocabulary entries written as "child (under parent)" explain hierarchy; return only the slug, never the annotation. A tag may describe what the imagery shows even when its slug is not printed as text. Return an empty tags array when the frames do not support a choice. Judge role independently from tags and the parent recording. Use commercial for a product/service offer, promo for promotion of a programme or network property, bumper for a brief transition into or out of a break, station_id for station identification, psa for a public-service message, trailer for promotion of a film or release, programme_fragment for material dependent on a larger programme, and non_filler for other independently bounded material that must not air as filler. Use ambiguous rather than guessing. Use unusable only when the frames are materially unassessable. Explain the observed visual evidence; never infer role from the generated filename or duration.

Live taxonomy vocabulary:
%s`, titleField, titleRule, vocab)
}
