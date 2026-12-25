package quality

import (
	"strings"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/release"
)

func titleSpec(pattern string, required, negate bool) ArrSpec {
	return ArrSpec{Name: pattern, Implementation: ArrSpecTitle, Pattern: pattern, Required: required, Negate: negate}
}

func sourceSpec(v int, required, negate bool) ArrSpec {
	return ArrSpec{Name: ArrSourceName(v), Implementation: ArrSpecSource, Value: v, Required: required, Negate: negate}
}

// TestArrFormatMatching pins Sonarr's rule (SpecificationMatchesGroup):
// specifications are grouped by type; a group fails when a required one is
// not satisfied or when none is satisfied; the format needs every group.
func TestArrFormatMatching(t *testing.T) {
	bd := ArrInput{Titles: []string{"[sam] Show - 01 [BD 1080p]"}, Group: "sam", Source: ArrSourceBluray, Resolution: 1080, Languages: []int{8}}
	web := ArrInput{Titles: []string{"[sam] Show - 01 [WEB 1080p]"}, Group: "sam", Source: ArrSourceWeb, Resolution: 1080, Languages: []int{8, 1}}
	cases := []struct {
		name  string
		specs []ArrSpec
		in    ArrInput
		want  bool
	}{
		{"no specification matches everything", nil, bd, true},
		{"one optional, satisfied", []ArrSpec{titleSpec(`\[sam\]`, false, false)}, bd, true},
		{"one optional, not satisfied", []ArrSpec{titleSpec(`\[smol\]`, false, false)}, bd, false},
		{"any of the optional ones of a type", []ArrSpec{titleSpec(`\[smol\]`, false, false), titleSpec(`\[sam\]`, false, false)}, bd, true},
		{"a required one that fails beats an optional one that holds", []ArrSpec{titleSpec(`\[sam\]`, false, false), titleSpec(`remux`, true, false)}, bd, false},
		{"only required ones: all must hold", []ArrSpec{titleSpec(`\[sam\]`, true, false), titleSpec(`1080p`, true, false)}, bd, true},
		{"a required one that holds is enough for its type", []ArrSpec{titleSpec(`\[sam\]`, true, false), titleSpec(`\[smol\]`, false, false)}, bd, true},
		{"each type is a group of its own: both must match", []ArrSpec{sourceSpec(ArrSourceBluray, false, false), sourceSpec(ArrSourceDVD, false, false), titleSpec(`\[sam\]`, false, false)}, bd, true},
		{"the title group matches, the source group does not", []ArrSpec{sourceSpec(ArrSourceBluray, false, false), sourceSpec(ArrSourceDVD, false, false), titleSpec(`\[sam\]`, false, false)}, web, false},
		{"negate inverts before the group rule", []ArrSpec{titleSpec(`\[smol\]`, false, true)}, bd, true},
		{"a negated required one that matches fails the format", []ArrSpec{titleSpec(`1080p`, false, false), titleSpec(`\[sam\]`, true, true)}, bd, false},
		{"negated source", []ArrSpec{sourceSpec(ArrSourceWeb, true, true)}, bd, true},
		{"patterns ignore case", []ArrSpec{titleSpec(`\[SAM\]`, true, false)}, bd, true},
		{"lookbehind and lookahead", []ArrSpec{titleSpec(`(?<!Not)-Vodes\b`, false, false), titleSpec(`\[sam\](?= Show)`, false, false)}, bd, true},
		{"group pattern on the parsed group", []ArrSpec{{Implementation: ArrSpecGroup, Pattern: `^(sam)$`}}, bd, true},
		{"group pattern, no group", []ArrSpec{{Implementation: ArrSpecGroup, Pattern: `^(sam)$`}}, ArrInput{Titles: bd.Titles}, false},
		{"negated group pattern, no group", []ArrSpec{{Implementation: ArrSpecGroup, Pattern: `^(sam)$`, Negate: true}}, ArrInput{Titles: bd.Titles}, true},
		{"resolution", []ArrSpec{{Implementation: ArrSpecResolution, Value: 1080, Required: true}}, bd, true},
		{"language", []ArrSpec{{Implementation: ArrSpecLanguage, Value: 1}}, web, true},
		{"language missing", []ArrSpec{{Implementation: ArrSpecLanguage, Value: 1}}, bd, false},
		{"original language is Japanese", []ArrSpec{{Implementation: ArrSpecLanguage, Value: -2}}, bd, true},
		{"except language: another one is there", []ArrSpec{{Implementation: ArrSpecLanguage, Value: 8, ExceptLanguage: true}}, web, true},
		{"except language: only that one", []ArrSpec{{Implementation: ArrSpecLanguage, Value: 8, ExceptLanguage: true}}, bd, false},
		{"an indexer flag is never set", []ArrSpec{{Implementation: ArrSpecIndexerFlag, Value: 16, Required: true}}, bd, false},
		{"the second title counts as Sonarr's file name does", []ArrSpec{titleSpec(`\[SeaDex Best\]`, true, false)},
			ArrInput{Titles: []string{"junk", "[sam] Show [SeaDex Best]"}}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ArrFormat{Name: "f", Specifications: tc.specs}.matches(tc.in.fold())
			if err != nil || got != tc.want {
				t.Errorf("matches = %v, %v; want %v", got, err, tc.want)
			}
		})
	}
}

func arrProfile(formats ...ArrFormat) Profile {
	p := Default()
	p.Arr = &Arr{UpgradeAllowed: true, MinFormatScore: 0, CutoffFormatScore: 1000, MinUpgradeFormatScore: 10, Cutoff: 100,
		Qualities: []ArrQualityItem{
			{ID: 1, Name: "SDTV", Allowed: false, Qualities: []ArrQuality{{ID: 1, Name: "SDTV", Source: "television", Resolution: 480}}},
			{ID: 3, Name: "WEBDL-1080p", Allowed: true, Qualities: []ArrQuality{{ID: 3, Name: "WEBDL-1080p", Source: "web", Resolution: 1080}}},
			{ID: 100, Name: "BD", Allowed: true, Qualities: []ArrQuality{
				{ID: 7, Name: "Bluray-1080p", Source: "bluray", Resolution: 1080}, {ID: 20, Name: "Bluray-1080p Remux", Source: "blurayRaw", Resolution: 1080}}},
		},
		Formats: formats}
	return p
}

func arrCand(title string) Candidate {
	rel := release.Release{Title: title}
	rel.Normalize()
	return Candidate{Key: title, Title: title, Attrs: rel.Attrs, Coverage: []domain.EpisodeRef{{AID: 1, Kind: domain.KindRegular, Number: 1}}}
}

func TestArrRegexTimeout(t *testing.T) {
	old := ArrRegexTimeout
	ArrRegexTimeout = 20 * time.Millisecond
	defer func() { ArrRegexTimeout = old }()
	// Catastrophic backtracking: every way to split the run of a's is tried.
	p := arrProfile(ArrFormat{Name: "Slow", Score: 5, Specifications: []ArrSpec{titleSpec(`^(a+)+$`, true, false)}})
	c := arrCand("[sam] Show - 01 [BD 1080p]")
	c.MatchTitles = []string{strings.Repeat("a", 64) + "!"}
	start := time.Now()
	d := Evaluate(p, c)
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("the evaluation took %s", took)
	}
	if d.Accepted || len(d.Rejections) != 1 || d.Rejections[0].Code != "format_timeout" || !strings.Contains(d.Rejections[0].Detail, `"Slow"`) {
		t.Fatalf("rejections = %+v", d.Rejections)
	}
}

func TestArrUncompilablePattern(t *testing.T) {
	bad := titleSpec(`(?<open`, true, false)
	if why := CheckArrSpec(bad); !strings.Contains(why, "does not compile") {
		t.Errorf("CheckArrSpec = %q", why)
	}
	p := arrProfile(ArrFormat{Name: "Broken", Score: 5, Specifications: []ArrSpec{bad}})
	if got := p.Validate()["arr.formats[0].specifications[0]"]; !strings.Contains(got, "does not compile") {
		t.Errorf("Validate = %v", p.Validate())
	}
	if why := CheckArrSpec(ArrSpec{Implementation: "SizeSpecification"}); !strings.Contains(why, "not supported") {
		t.Errorf("CheckArrSpec = %q", why)
	}
}

func TestArrQualityOf(t *testing.T) {
	cases := []struct {
		title       string
		source, res int
		ok          bool
	}{
		{"[g] Show - 01 [BD 1080p]", ArrSourceBluray, 1080, true},
		{"[g] Show - 01 [BD Remux 1080p]", ArrSourceBlurayRaw, 1080, true},
		{"[g] Show - 01 [BD Remux]", ArrSourceBlurayRaw, 1080, true},
		{"[g] Show - 01 [BD]", ArrSourceBluray, 720, true},
		{"[g] Show - 01 [BD 480p]", ArrSourceBluray, 480, true},
		{"[g] Show - 01 [WEB-DL 1080p]", ArrSourceWeb, 1080, true},
		{"[g] Show - 01 [WEBRip 720p]", ArrSourceWebRip, 720, true},
		{"[g] Show - 01 [WEB-DL]", ArrSourceWeb, 480, true},
		{"[g] Show - 01 [DVD 480p]", ArrSourceDVD, 480, true},
		{"[g] Show - 01 [HDTV 720p]", ArrSourceTelevision, 720, true},
		{"[g] Show - 01 (1080p)", ArrSourceTelevision, 1080, true},
		{"[g] Show - 01 (480p)", ArrSourceTelevision, 480, true},
		{"[g] Show - 01", ArrSourceUnknown, 0, false},
	}
	for _, tc := range cases {
		s, r, ok := ArrQualityOf(arrCand(tc.title).Attrs)
		if s != tc.source || r != tc.res || ok != tc.ok {
			t.Errorf("%s: %s %d %v, want %s %d %v", tc.title, ArrSourceName(s), r, ok, ArrSourceName(tc.source), tc.res, tc.ok)
		}
	}
}

// TestArrScoreOrder pins the order Sonarr compares in: the quality item
// first, the format score second; Kura's tie-breakers stay below one
// format point, and the qualities of one group are equal.
func TestArrScoreOrder(t *testing.T) {
	p := arrProfile(
		ArrFormat{Name: "Good", Score: 500, Specifications: []ArrSpec{titleSpec(`\[good\]`, true, false)}},
		ArrFormat{Name: "Point", Score: 1, Specifications: []ArrSpec{titleSpec(`\[point\]`, true, false)}},
	)
	score := func(title string) int {
		d := Evaluate(p, arrCand(title))
		if !d.Accepted {
			t.Fatalf("%s: rejected %+v", title, d.Rejections)
		}
		return d.Score
	}
	webGood, bdPlain := score("[good] Show - 01 [WEB-DL 1080p]"), score("[x] Show - 01 [BD 1080p]")
	if webGood >= bdPlain {
		t.Errorf("a better format score (%d) outranked a better quality (%d)", webGood, bdPlain)
	}
	if a, b := score("[x] Show - 01 [BD 1080p]"), score("[x] Show - 01 [BD Remux 1080p]"); a != b {
		t.Errorf("two qualities of one group score %d and %d", a, b)
	}
	if a, b := score("[point] Show - 01 [BD 1080p]"), score("[x] Show - 01v9 [BD 1080p]"); a <= b {
		t.Errorf("one format point (%d) does not outrank every tie-breaker (%d)", a, b)
	}
	if a, b := score("[x] Show - 01v2 [BD 1080p]"), score("[x] Show - 01 [BD 1080p]"); a <= b {
		t.Errorf("the version tie-breaker is gone: %d against %d", a, b)
	}
	d := Evaluate(p, arrCand("[x] Show - 01 [HDTV 480p]"))
	if d.Accepted || d.Rejections[0].Code != "quality_not_allowed" {
		t.Errorf("SDTV: %+v", d.Rejections)
	}
	// Kura's own bands are replaced: no group tier, no source ladder.
	for _, c := range Evaluate(p, arrCand("[MTBB] Show - 01 [BD 1080p FLAC]")).Contributions {
		if c.Band != BandArrQuality && c.Band != BandArrFormat && c.Band != BandTieBreak {
			t.Errorf("contribution of Kura's own model under an arr profile: %+v", c)
		}
	}
}

// TestArrCutoffAndUpgrade follows UpgradableSpecification: an episode is
// good enough at the cutoff quality with the cutoff format score; below
// that, a higher quality item upgrades, and inside one item only a format
// score that is higher by the minimum increment.
func TestArrCutoffAndUpgrade(t *testing.T) {
	p := arrProfile(
		ArrFormat{Name: "Top", Score: 1000, Specifications: []ArrSpec{titleSpec(`\[top\]`, true, false)}},
		ArrFormat{Name: "Good", Score: 500, Specifications: []ArrSpec{titleSpec(`\[good\]`, true, false)}},
		ArrFormat{Name: "Five", Score: 5, Specifications: []ArrSpec{titleSpec(`\[five\]`, true, false)}},
	)
	ref := domain.EpisodeRef{AID: 1, Kind: domain.KindRegular, Number: 1}
	wanted := map[domain.EpisodeRef]bool{ref: true}
	existing := func(title string) Existing {
		c := arrCand(title)
		return EvaluateExisting(p, 1, c.Attrs, []string{title}, "", false, false)
	}
	action := func(have, cand string) string {
		c := arrCand(cand)
		d := Evaluate(p, c)
		return Compare(p, c, d, wanted, map[domain.EpisodeRef]Existing{ref: existing(have)}).Action
	}
	if !existing("[top] Show - 01 [BD 1080p]").MeetsCutoff {
		t.Error("the cutoff quality with the cutoff score does not meet the cutoff")
	}
	if existing("[good] Show - 01 [BD 1080p]").MeetsCutoff || existing("[top] Show - 01 [WEB-DL 1080p]").MeetsCutoff {
		t.Error("a release below the cutoff score, or below the cutoff quality, meets the cutoff")
	}
	cases := []struct{ have, cand, want string }{
		{"[top] Show - 01 [BD 1080p]", "[top] [good] Show - 01 [BD 1080p]", ActionSkip},         // at the cutoff
		{"[x] Show - 01 [WEB-DL 1080p]", "[x] Show - 01 [BD 1080p]", ActionUpgrade},             // a higher quality item
		{"[good] Show - 01 [BD 1080p]", "[top] Show - 01 [WEB-DL 1080p]", ActionSkip},           // a lower quality item, whatever the score
		{"[x] Show - 01 [BD 1080p]", "[good] Show - 01 [BD 1080p]", ActionUpgrade},              // same item, better score
		{"[x] Show - 01 [BD 1080p]", "[five] Show - 01 [BD 1080p]", ActionSkip},                 // below the minimum increment of 10
		{"[good] Show - 01 [BD 1080p]", "[good] Show - 01 [BD 1080p] [batch]", ActionSkip},      // the same score
		{"[top] Show - 01 [WEB-DL 1080p]", "[top] [good] Show - 01 [WEB-DL 1080p]", ActionSkip}, // the format score is at the cutoff already
	}
	for _, tc := range cases {
		if got := action(tc.have, tc.cand); got != tc.want {
			t.Errorf("have %q, candidate %q: %s, want %s", tc.have, tc.cand, got, tc.want)
		}
	}
	p.Arr.UpgradeAllowed = false
	if got := action("[x] Show - 01 [WEB-DL 1080p]", "[x] Show - 01 [BD 1080p]"); got != ActionSkip {
		t.Errorf("with Sonarr's upgrade switch off: %s", got)
	}
}

// TestArrSeaDexUpgradeTarget: in mode upgrade_target the best pick replaces
// anything else, whatever Sonarr's cutoff and scores say, and once.
func TestArrSeaDexUpgradeTarget(t *testing.T) {
	p := arrProfile(ArrFormat{Name: "Top", Score: 1000, Specifications: []ArrSpec{titleSpec(`\[top\]`, true, false)}})
	p.SeaDex = SeaDexUpgradeTarget
	ref := domain.EpisodeRef{AID: 1, Kind: domain.KindRegular, Number: 1}
	action := func(have, haveMark, title, mark string) string {
		h, c := arrCand(have), arrCand(title)
		c.SeaDex, c.SeaDexListed = mark, true
		ex := EvaluateExisting(p, 1, h.Attrs, []string{have}, haveMark, true, false)
		return Compare(p, c, Evaluate(p, c), map[domain.EpisodeRef]bool{ref: true}, map[domain.EpisodeRef]Existing{ref: ex}).Action
	}
	const top, pick = "[top] Show - 01 [BD 1080p]", "[pick] Show - 01 [BD 1080p]"
	for _, tc := range []struct{ name, have, haveMark, cand, mark, want string }{
		{"the pick over a release at Sonarr's cutoff", top, "", pick, SeaDexBest, ActionUpgrade},
		{"the pick in a lower quality", top, "", "[pick] Show - 01 [WEB-DL 1080p]", SeaDexBest, ActionUpgrade},
		{"an alternative is not the target", top, "", pick, SeaDexAlt, ActionSkip},
		{"the pick is in the library", pick, SeaDexBest, pick, SeaDexBest, ActionSkip},
	} {
		if got := action(tc.have, tc.haveMark, tc.cand, tc.mark); got != tc.want {
			t.Errorf("%s: %s, want %s", tc.name, got, tc.want)
		}
	}
	// The pick outscores a better quality, so the plan takes it and the
	// library publishes it.
	low, high := arrCand("[pick] Show - 01 [WEB-DL 1080p]"), arrCand(top)
	low.SeaDex, low.SeaDexListed, high.SeaDexListed = SeaDexBest, true, true
	if plan := Optimise(p, []Candidate{high, low}, []domain.EpisodeRef{ref}, nil); len(plan.Chosen) != 1 || plan.Chosen[0].Index != 1 {
		t.Errorf("the plan took %+v, want the pick", plan.Chosen)
	}
	p.Upgrades.Allowed = false
	if got := action(top, "", pick, SeaDexBest); got != ActionSkip {
		t.Errorf("with upgrades off: %s", got)
	}
}

// TestArrQualityOutweighsFormats: the highest and the lowest format score
// that count do not make up for one quality item.
func TestArrQualityOutweighsFormats(t *testing.T) {
	p := arrProfile(ArrFormat{Name: "Up", Score: 1_000_000, Specifications: []ArrSpec{titleSpec(`\[up\]`, true, false)}},
		ArrFormat{Name: "Down", Score: -1_000_000, Specifications: []ArrSpec{titleSpec(`\[down\]`, true, false)}})
	bd, web := arrCand("[down] Show - 01 [BD 1080p]"), arrCand("[up] Show - 01v2 [WEB-DL 1080p]")
	if high, low := Evaluate(p, bd).Score, Evaluate(p, web).Score; high <= low {
		t.Errorf("the better quality scores %d, the worse one %d", high, low)
	}
}

// TestArrOptimiserMargins pins the two meanings a band has for the
// optimiser under an arr profile: comparable is 100 format points, and a
// whole band is a quality item or 1000 format points.
func TestArrOptimiserMargins(t *testing.T) {
	tier := func(n, score int) ArrFormat {
		name := "T" + string(rune('0'+n))
		return ArrFormat{Name: name, Score: score, Specifications: []ArrSpec{titleSpec(`\[`+name+`\]`, true, false)}}
	}
	p := arrProfile(tier(1, 1600), tier(2, 1500), tier(3, 1400), tier(9, 500))
	p.Batch = BatchNeutral
	single := func(tag string, n int) Candidate {
		c := arrCand("[" + tag + "] Show - 0" + string(rune('0'+n)) + " [BD 1080p]")
		c.Coverage = span(1, n)[n-1:]
		return c
	}
	batch := func(tag string) Candidate {
		c := arrCand("[" + tag + "] Show [BD 1080p] [Batch]")
		c.Coverage = span(1, 3)
		return c
	}
	chosen := func(cands ...Candidate) string {
		plan := Optimise(p, cands, span(1, 3), nil)
		var out []string
		for _, ch := range plan.Chosen {
			out = append(out, cands[ch.Index].Title[:4])
		}
		return strings.Join(out, " ")
	}
	part := func(tag string) Candidate {
		c := arrCand("[" + tag + "] Show - 01-02 [BD 1080p]")
		c.Coverage = span(1, 2)
		return c
	}
	singles := []Candidate{single("T1", 1), single("T1", 2), single("T1", 3)}
	// Comparable: a release may take an episode when it is within 100
	// format points of the best release for it.
	if got := chosen(append(singles, part("T2"))...); got != "[T2] [T1]" {
		t.Errorf("a two-episode release 100 format points below the singles: chose %q, want it and one single", got)
	}
	if got := chosen(append(singles, part("T3"))...); got != "[T1] [T1] [T1]" {
		t.Errorf("a two-episode release 200 format points below the singles: chose %q, want the singles", got)
	}
	// One release instead of a patchwork: the weakest part decides, and a
	// whole band is 1000 format points.
	if got := chosen(append(singles, batch("T3"))...); got != "[T3]" {
		t.Errorf("a complete release 200 points below the singles: chose %q, want it whole", got)
	}
	if got := chosen(append(singles, batch("T9"))...); got != "[T1] [T1] [T1]" {
		t.Errorf("a complete release 1100 points below the singles: chose %q, want the singles", got)
	}
	// A lower quality item is a whole band whatever the format score.
	web := arrCand("[T1] Show [WEB-DL 1080p] [Batch]")
	web.Coverage = span(1, 3)
	if got := chosen(append([]Candidate{single("T9", 1), single("T9", 2), single("T9", 3)}, web)...); got != "[T9] [T9] [T9]" {
		t.Errorf("a complete release of a lower quality item: chose %q, want the singles", got)
	}
}
