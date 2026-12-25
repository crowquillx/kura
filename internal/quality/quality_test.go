package quality

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/fsmeta"
	"github.com/crowquillx/kura/internal/release"
)

func TestNoContentReads(t *testing.T) { fsmeta.AssertNoContentReads(t, ".") }

func eps(nums ...int) []domain.EpisodeRef {
	var out []domain.EpisodeRef
	for _, n := range nums {
		out = append(out, domain.EpisodeRef{AID: 1, Kind: domain.KindRegular, Number: n})
	}
	return out
}

func span(a, b int) []domain.EpisodeRef {
	var out []domain.EpisodeRef
	for n := a; n <= b; n++ {
		out = append(out, domain.EpisodeRef{AID: 1, Kind: domain.KindRegular, Number: n})
	}
	return out
}

// cand builds a candidate from a release title, the way a search does.
func cand(title string, coverage []domain.EpisodeRef, mod ...func(*Candidate)) Candidate {
	r := release.Release{Title: title, Size: int64(len(coverage)) * 700 << 20}
	r.Normalize()
	c := Candidate{Key: title, Title: title, Attrs: r.Attrs, Size: r.Size, Coverage: coverage, Indexer: "nyaa"}
	for _, m := range mod {
		m(&c)
	}
	return c
}

func codes(d Decision) []string {
	out := []string{}
	for _, r := range d.Rejections {
		out = append(out, r.Code)
	}
	return out
}

func find(d Decision, rule string) (Contribution, bool) {
	for _, c := range d.Contributions {
		if c.Rule == rule || strings.HasPrefix(c.Rule, rule+":") {
			return c, true
		}
	}
	return Contribution{}, false
}

func TestEvaluateRejections(t *testing.T) {
	strictASS := func(p *Profile) { p.Subtitles.ASS, p.Subtitles.ASSStrict = Require, true }
	cases := []struct {
		name    string
		profile func(*Profile)
		cand    Candidate
		want    []string // rejection codes, in order
	}{
		{"a plain simulcast release is accepted", nil,
			cand("[SubsPlease] Kura no Shiro - 03 (1080p) [ABCD1234].mkv", eps(3)), []string{}},
		{"russian dub pack when Japanese audio is required", nil,
			cand("[AniLibria] Kura no Shiro (01-04) [WEBRip 1080p] [RUS Dub]", span(1, 4)), []string{"audio_language_missing"}},
		{"unknown subtitle format does not satisfy require-ASS in strict mode", strictASS,
			cand("[SubsPlease] Kura no Shiro - 03 (1080p).mkv", eps(3)), []string{"unconfirmed_subtitle_format"}},
		{"a stated ASS format satisfies require-ASS in strict mode", strictASS,
			cand("[G] Kura no Shiro - 03 [BD 1080p] [ASS]", eps(3)), []string{}},
		{"a stated other format is a mismatch, not unconfirmed", strictASS,
			cand("[G] Kura no Shiro - 03 [BD 1080p] [SRT]", eps(3)), []string{"subtitle_format_not_ass"}},
		{"inferred Japanese audio is rejected only when audio is strict", func(p *Profile) { p.Audio.Strict = true },
			cand("[SubsPlease] Kura no Shiro - 03 (1080p).mkv", eps(3)), []string{"unconfirmed_audio_language"}},
		{"resolution bounds", nil,
			cand("[G] Kura no Shiro - 03 [BD 2160p]", eps(3)), []string{"resolution_too_high"}},
		{"a rejected group", nil,
			cand("[DeadFish] Kura no Shiro - 03 [BD 720p]", eps(3)), []string{"group_rejected"}},
		{"a source outside the ladder", func(p *Profile) { p.Sources = []string{"bd_remux", "bd"}; p.Cutoff.Source = "bd" },
			cand("[G] Kura no Shiro - 03 [WEB 1080p]", eps(3)), []string{"source_not_allowed"}},
		{"too small per episode", nil,
			cand("[G] Kura no Shiro (01-04) [BD 1080p]", span(1, 4), func(c *Candidate) { c.Size = 40 << 20 }), []string{"size_too_small"}},
		{"per-minute bounds apply when the runtime is known", func(p *Profile) { p.Size.MaxMBPerMinute = 20 },
			cand("[G] Kura no Shiro - 03 [BD 1080p]", eps(3), func(c *Candidate) { c.RuntimeMinutes = 24 }), []string{"size_too_large"}},
		{"per-episode bounds stay when no per-minute bound is set", func(p *Profile) { p.Size.MaxMBPerEpisode = 100 },
			cand("[G] Kura no Shiro - 03 [BD 1080p]", eps(3), func(c *Candidate) { c.RuntimeMinutes = 24 }), []string{"size_too_large"}},
		{"off target, blocklisted and uncovered are typed", nil,
			cand("[G] Other Show - 03 [BD 1080p]", nil, func(c *Candidate) { c.OffTarget, c.Blocklisted, c.BlockReason = true, true, "not_cached" }),
			[]string{"blocklisted", "off_target", "no_coverage"}},
		{"dual audio unwanted", func(p *Profile) { p.Audio.DualAudio = DualUnwanted },
			cand("[G] Kura no Shiro - 03 [BD 1080p] [Dual Audio]", eps(3)), []string{"dual_audio_unwanted"}},
		{"dual audio required strictly, not stated", func(p *Profile) { p.Audio.DualAudio, p.Audio.DualAudioStrict = DualRequired, true },
			cand("[G] Kura no Shiro - 03 [BD 1080p]", eps(3)), []string{"unconfirmed_dual_audio"}},
		{"signs-only subtitles", nil,
			cand("[G] Kura no Shiro - 03 [BD 1080p] [Signs & Songs]", eps(3), func(c *Candidate) {
				c.Attrs.SignsOnly = release.Flag{Value: true, Provenance: release.Parsed}
			}), []string{"signs_only"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := Default()
			if c.profile != nil {
				c.profile(&p)
			}
			if bad := p.Validate(); len(bad) > 0 {
				t.Fatalf("test profile is not valid: %v", bad)
			}
			d := Evaluate(p, c.cand)
			if got := codes(d); !reflect.DeepEqual(got, c.want) {
				t.Errorf("rejections %v, want %v", got, c.want)
			}
			if d.Accepted != (len(c.want) == 0) {
				t.Errorf("accepted = %v with rejections %v", d.Accepted, codes(d))
			}
			sum := 0
			for _, k := range d.Contributions {
				sum += k.Points
				if k.Rule == "" || k.Band == "" {
					t.Errorf("unattributed contribution %+v", k)
				}
			}
			if sum != d.Score {
				t.Errorf("score %d is not the sum of its contributions %d", d.Score, sum)
			}
		})
	}
}

func TestUnknownScoresReducedAndSaysSo(t *testing.T) {
	p := Default()
	p.Subtitles.ASS = Require // not strict
	d := Evaluate(p, cand("[SubsPlease] Kura no Shiro - 03 (1080p).mkv", eps(3)))
	if !d.Accepted {
		t.Fatalf("rejected: %v", codes(d))
	}
	ass, ok := find(d, "subtitle_format_ass")
	if !ok || ass.Points != 0 || ass.Provenance != release.Unknown || !strings.Contains(ass.Note, "unknown") {
		t.Errorf("ASS contribution %+v", ass)
	}
	audio, ok := find(d, "audio_languages")
	if !ok || audio.Points != pointsPreference/2 || audio.Provenance != release.Inferred || !strings.Contains(audio.Note, "inferred") {
		t.Errorf("audio contribution %+v", audio)
	}
	stated := Evaluate(p, cand("[G] Kura no Shiro - 03 (1080p) [ASS]", eps(3)))
	if c, _ := find(stated, "subtitle_format_ass"); c.Points != pointsPreference || c.Provenance != release.Parsed {
		t.Errorf("a parsed ASS tag scores in full: %+v", c)
	}
}

func TestBandsDoNotLeak(t *testing.T) {
	p := Default()
	// Every preference a WEB release can collect must not outvote one
	// source rung, and a full group tier must not outvote the resolution.
	web := Evaluate(p, cand("[MTBB] Kura no Shiro - 03v9 [WEB 1080p HEVC 10bit FLAC] [ASS] [Uncensored] [Dual Audio]", eps(3)))
	bd := Evaluate(p, cand("[Nobody] Kura no Shiro - 03 [BD 1080p]", eps(3)))
	if !(bd.Score > web.Score) {
		t.Errorf("BD %d must outrank the best WEB %d", bd.Score, web.Score)
	}
	hi := Evaluate(p, cand("[Nobody] Kura no Shiro - 03 [BD 1080p]", eps(3)))
	lo := Evaluate(p, cand("[MTBB] Kura no Shiro - 03 [BD 720p]", eps(3)))
	if !(hi.Score > lo.Score) {
		t.Errorf("preferred resolution %d must outrank a top group at another resolution %d", hi.Score, lo.Score)
	}
	v1 := Evaluate(p, cand("[SubsPlease] Kura no Shiro - 03 (1080p)", eps(3)))
	v2 := Evaluate(p, cand("[SubsPlease] Kura no Shiro - 03v2 (1080p)", eps(3)))
	if v2.Score-v1.Score != 2*stepVersion {
		t.Errorf("v2 %d, v1 %d", v2.Score, v1.Score)
	}
}

func existing(p Profile, title string, id int64) Existing {
	c := cand(title, eps(1))
	return EvaluateExisting(p, id, c.Attrs, nil, "", false, false)
}

func TestCompare(t *testing.T) {
	p := Default()
	web := "[SubsPlease] Kura no Shiro - 03 (1080p)"
	cases := []struct {
		name    string
		profile func(*Profile)
		cand    string
		have    string // the library's release for episode 3; "" when missing
		wanted  bool
		action  string
		reason  string
	}{
		{"missing and wanted is a grab", nil, web, "", true, ActionGrab, "covers 1 wanted"},
		{"a BD release upgrades a WEB episode", nil, "[MTBB] Kura no Shiro - 03 [BD 1080p]", web, true, ActionUpgrade, "improves 1"},
		{"an episode at the cutoff is left alone", nil, "[MTBB] Kura no Shiro - 03 [BD 1080p]", "[Nobody] Kura no Shiro - 03 [BD 1080p]", true, ActionSkip, "at the cutoff"},
		{"v2 of the same group and source upgrades whatever the increment", func(p *Profile) { p.Upgrades.MinIncrement = 5000 },
			"[SubsPlease] Kura no Shiro - 03v2 (1080p)", web, true, ActionUpgrade, "improves 1"},
		{"v2 of another group needs the increment", func(p *Profile) { p.Upgrades.MinIncrement = 5000 },
			"[Erai-raws] Kura no Shiro - 03v2 (1080p)", web, true, ActionSkip, "not 5000 above"},
		{"upgrades off", func(p *Profile) { p.Upgrades.Allowed = false }, "[MTBB] Kura no Shiro - 03 [BD 1080p]", web, true, ActionSkip, "does not allow upgrades"},
		{"an owned episode the monitor does not want is needless", nil, "[MTBB] Kura no Shiro - 03 [BD 1080p]", web, false, ActionSkip, "covers nothing"},
		{"a rejected release is skipped with its code", nil, "[AniLibria] Kura no Shiro - 03 [WEBRip 1080p] [RUS Dub]", "", true, ActionSkip, "rejected: audio_language_missing"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := p
			if c.profile != nil {
				c.profile(&p)
			}
			k := cand(c.cand, eps(3))
			have := map[domain.EpisodeRef]Existing{}
			if c.have != "" {
				have[eps(3)[0]] = existing(p, c.have, 7)
			}
			wanted := map[domain.EpisodeRef]bool{}
			if c.wanted {
				wanted[eps(3)[0]] = true
			}
			v := Compare(p, k, Evaluate(p, k), wanted, have)
			if v.Action != c.action || !strings.Contains(v.Reason, c.reason) {
				t.Errorf("action %q reason %q, want %q containing %q", v.Action, v.Reason, c.action, c.reason)
			}
		})
	}
}

// TestBandsOutweighTheOnesBelow: the least step of a band is larger than the
// most the lower bands add, up to the nine group tiers a profile may have.
func TestBandsOutweighTheOnesBelow(t *testing.T) {
	for n := 1; n <= 9; n++ {
		p := Default()
		p.SeaDex = SeaDexPrefer
		tiers := [][]string{{"Top"}}
		for len(tiers) < n {
			tiers = append(tiers, []string{"Tier" + string(rune('1'+len(tiers)))})
		}
		p.Groups.Tiers = map[string][][]string{"bd": tiers, "other": tiers}
		if bad := p.Validate(); len(bad) > 0 {
			t.Fatal(bad)
		}
		score := func(title, mark string) int {
			return Evaluate(p, cand(title, eps(3), func(c *Candidate) { c.SeaDex = mark })).Score
		}
		perks := " [HEVC 10bit FLAC] [Dual Audio] [ASS] [Uncensored]"
		for _, c := range []struct{ name, high, highMark, low, lowMark string }{
			{"preferred height over allowed", "[Nobody] Show - 03 [BD 1080p]", "", "[Top] Show - 03v2 [BD 720p]" + perks, ""},
			{"allowed height over unknown", "[Nobody] Show - 03 [BD 720p]", "", "[Top] Show - 03v2 [BD]" + perks, ""},
			{"SeaDex alternative over no pick", "[Nobody] Show - 03", SeaDexAlt, "[Top] Show - 03v2 [BD Remux 1080p]" + perks, ""},
			{"SeaDex best over alternative", "[Nobody] Show - 03", SeaDexBest, "[Top] Show - 03v2 [BD Remux 1080p]" + perks, SeaDexAlt},
		} {
			if high, low := score(c.high, c.highMark), score(c.low, c.lowMark); high <= low {
				t.Errorf("%d tiers, %s: %d against %d", n, c.name, high, low)
			}
		}
	}
}

// TestSeaDexModes: the SeaDex best pick is a WEB release; a BD release from
// a listed group scores higher without the curated band.
func TestSeaDexModes(t *testing.T) {
	best := func(c *Candidate) { c.SeaDex, c.SeaDexListed = SeaDexBest, true }
	listed := func(c *Candidate) { c.SeaDexListed = true }
	pick := "[Chihiro] Kura no Shiro - 03 [WEB 1080p]"
	other := "[Kulot] Kura no Shiro - 03 [BD 1080p]"
	cases := []struct {
		mode       string
		chosen     string
		otherCodes []string
		// existingOther: the library holds the non-SeaDex BD release; what
		// does the SeaDex pick do to it?
		overExisting string
	}{
		{SeaDexIgnore, other, []string{}, ActionSkip},
		{SeaDexPrefer, pick, []string{}, ActionSkip},              // the BD episode is at the cutoff
		{SeaDexRequire, pick, []string{"not_seadex"}, ActionSkip}, // same cutoff rule
		{SeaDexUpgradeTarget, pick, []string{}, ActionUpgrade},    // only the pick meets the cutoff
	}
	for _, c := range cases {
		t.Run(c.mode, func(t *testing.T) {
			p := Default()
			p.SeaDex = c.mode
			cands := []Candidate{cand(pick, eps(3), best), cand(other, eps(3), listed)}
			plan := Optimise(p, cands, eps(3), nil)
			if len(plan.Chosen) != 1 || cands[plan.Chosen[0].Index].Title != c.chosen {
				t.Fatalf("chose %+v, want %q; %v", plan.Chosen, c.chosen, plan.Explanation)
			}
			if got := codes(plan.Scored[1].Decision); !reflect.DeepEqual(got, c.otherCodes) {
				t.Errorf("non-SeaDex rejections %v, want %v", got, c.otherCodes)
			}
			have := map[domain.EpisodeRef]Existing{eps(3)[0]: EvaluateExisting(p, 9, cands[1].Attrs, nil, "", true, false)}
			v := Compare(p, cands[0], Evaluate(p, cands[0]), map[domain.EpisodeRef]bool{eps(3)[0]: true}, have)
			if v.Action != c.overExisting {
				t.Errorf("the SeaDex pick over an existing BD episode: %q (%s), want %q", v.Action, v.Reason, c.overExisting)
			}
		})
	}
	// "require" applies only when SeaDex lists the anime at all.
	p := Default()
	p.SeaDex = SeaDexRequire
	if d := Evaluate(p, cand(other, eps(3))); !d.Accepted {
		t.Errorf("an anime SeaDex does not list must not be blocked by require: %v", codes(d))
	}
}

func titles(plan Plan, cands []Candidate) []string {
	out := []string{}
	for _, c := range plan.Chosen {
		out = append(out, cands[c.Index].Title)
	}
	return out
}

func TestOptimise(t *testing.T) {
	p := Default()
	single := func(n int, group string) Candidate {
		return cand("["+group+"] Kura no Shiro - "+string(rune('0'+n/10))+string(rune('0'+n%10))+" [BD 1080p]", eps(n))
	}
	batch := cand("[Kulot] Kura no Shiro (01-12) [BD 1080p]", span(1, 12))
	bdHave := func(from, to int) map[domain.EpisodeRef]Existing {
		have := map[domain.EpisodeRef]Existing{}
		for _, r := range span(from, to) {
			have[r] = existing(p, "[Kulot] Kura no Shiro - 01 [BD 1080p]", int64(r.Number))
		}
		return have
	}
	cases := []struct {
		name   string
		cands  []Candidate
		wanted []domain.EpisodeRef
		have   map[domain.EpisodeRef]Existing
		want   []string
		says   string
	}{
		{name: "a batch that would replace a complete collection to add one episode loses to the single",
			cands: []Candidate{batch, single(12, "Kulot")}, wanted: eps(12), have: bdHave(1, 11),
			want: []string{single(12, "Kulot").Title}, says: "needlessly replace or duplicate 11"},
		{name: "even a better batch does not replace episodes at the cutoff for one missing episode",
			cands: []Candidate{cand("[MTBB] Kura no Shiro (01-12) [BD 1080p]", span(1, 12)), single(12, "Nobody")}, wanted: eps(12), have: bdHave(1, 11),
			want: []string{single(12, "Nobody").Title}},
		{name: "one batch beats many comparable singles",
			cands:  []Candidate{single(1, "Kulot"), single(2, "Kulot"), single(3, "Kulot"), cand("[Kulot] Kura no Shiro (01-03) [BD 1080p]", span(1, 3))},
			wanted: span(1, 3), want: []string{"[Kulot] Kura no Shiro (01-03) [BD 1080p]"}},
		{name: "a batch far below the singles does not take their episodes",
			cands:  []Candidate{single(1, "Kulot"), single(2, "Kulot"), cand("[Nobody] Kura no Shiro (01-02) [WEB 720p]", span(1, 2))},
			wanted: span(1, 2), want: []string{single(1, "Kulot").Title, single(2, "Kulot").Title}},
		{name: "a batch fills what the singles leave, and a covered single is dropped",
			cands:  []Candidate{single(1, "Kulot"), cand("[Kulot] Kura no Shiro (01-04) [BD 1080p]", span(1, 4))},
			wanted: span(1, 4), want: []string{"[Kulot] Kura no Shiro (01-04) [BD 1080p]"}},
		{name: "one complete batch beats a patchwork whose parts are a little better",
			cands:  []Candidate{single(1, "MTBB"), single(2, "MTBB"), single(3, "Nobody"), cand("[Nobody] Kura no Shiro (01-03) [BD 1080p]", span(1, 3))},
			wanted: span(1, 3), want: []string{"[Nobody] Kura no Shiro (01-03) [BD 1080p]"}, says: "whole instead of 3 releases"},
		{name: "a patchwork with one part a source rung better is still only as good as its weakest part",
			cands: []Candidate{cand("[Nobody] Kura no Shiro - 01 [BD Remux 1080p]", eps(1)), single(2, "Kulot"), single(3, "Kulot"),
				cand("[Nobody] Kura no Shiro (01-03) [BD 1080p]", span(1, 3))},
			wanted: span(1, 3), want: []string{"[Nobody] Kura no Shiro (01-03) [BD 1080p]"}, says: "whole instead of"},
		{name: "a patchwork that is a source rung better throughout keeps its episodes",
			cands: []Candidate{cand("[Nobody] Kura no Shiro - 01 [BD Remux 1080p]", eps(1)), cand("[Nobody] Kura no Shiro - 02 [BD Remux 1080p]", eps(2)),
				cand("[MTBB] Kura no Shiro (01-02) [BD 1080p]", span(1, 2))},
			wanted: span(1, 2), want: []string{"[Nobody] Kura no Shiro - 01 [BD Remux 1080p]", "[Nobody] Kura no Shiro - 02 [BD Remux 1080p]"}},
		{name: "of two complete batches the better one replaces the patchwork",
			cands: []Candidate{single(1, "MTBB"), single(2, "MTBB"), single(3, "Nobody"), cand("[Nobody] Kura no Shiro (01-03) [BD 1080p]", span(1, 3)),
				cand("[Nobody] Kura no Shiro (01-03) [BD Remux 1080p]", span(1, 3))},
			wanted: span(1, 3), want: []string{"[Nobody] Kura no Shiro (01-03) [BD Remux 1080p]"}},
		{name: "a complete batch that would needlessly replace owned episodes does not replace a patchwork",
			cands: []Candidate{single(11, "MTBB"), single(12, "MTBB"), cand("[Nobody] Kura no Shiro (01-12) [BD 1080p]", span(1, 12))}, wanted: span(11, 12), have: bdHave(1, 10),
			want: []string{single(11, "MTBB").Title, single(12, "MTBB").Title}},
		{name: "rejected releases are never chosen and the episode is reported uncovered",
			cands:  []Candidate{cand("[AniLibria] Kura no Shiro - 01 [WEBRip 1080p] [RUS Dub]", eps(1))},
			wanted: eps(1), want: []string{}, says: "no accepted release covers episode(s) 1"},
		{name: "ties break on the candidate key",
			cands:  []Candidate{cand("[Nobody] Kura no Shiro - 01 [BD 1080p] b", eps(1)), cand("[Nobody] Kura no Shiro - 01 [BD 1080p] a", eps(1))},
			wanted: eps(1), want: []string{"[Nobody] Kura no Shiro - 01 [BD 1080p] a"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			plan := Optimise(p, c.cands, c.wanted, c.have)
			if got := titles(plan, c.cands); !reflect.DeepEqual(got, c.want) {
				t.Fatalf("chose %v, want %v\n%s", got, c.want, strings.Join(plan.Explanation, "\n"))
			}
			if c.says != "" && !strings.Contains(strings.Join(plan.Explanation, "\n"), c.says) {
				t.Errorf("explanation lacks %q:\n%s", c.says, strings.Join(plan.Explanation, "\n"))
			}
			// Deterministic: the same input reversed gives the same choice.
			rev := append([]Candidate(nil), c.cands...)
			for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
				rev[i], rev[j] = rev[j], rev[i]
			}
			again := Optimise(p, rev, c.wanted, c.have)
			got, want := titles(again, rev), append([]string{}, c.want...)
			if len(got) != len(want) {
				t.Fatalf("reversed input chose %v, want %v", got, want)
			}
			seen := map[string]bool{}
			for _, g := range got {
				seen[g] = true
			}
			for _, w := range want {
				if !seen[w] {
					t.Errorf("reversed input chose %v, want %v", got, want)
				}
			}
		})
	}
}

// TestBatchAvoidKeepsThePatchwork: the rule that takes one complete release
// instead of several does not apply to a profile that avoids batches.
func TestBatchAvoidKeepsThePatchwork(t *testing.T) {
	cands := []Candidate{cand("[MTBB] Kura no Shiro - 01 [BD 1080p]", eps(1)), cand("[MTBB] Kura no Shiro - 02 [BD 1080p]", eps(2)),
		cand("[Nobody] Kura no Shiro (01-02) [BD 1080p]", span(1, 2))}
	p := Default()
	if got := titles(Optimise(p, cands, span(1, 2), nil), cands); len(got) != 1 || got[0] != cands[2].Title {
		t.Fatalf("batch preferred: chose %v", got)
	}
	p.Batch = BatchAvoid
	if got := titles(Optimise(p, cands, span(1, 2), nil), cands); len(got) != 2 {
		t.Fatalf("batch avoided: chose %v", got)
	}
}

func TestAlternativesAreOrderedFallbacks(t *testing.T) {
	p := Default()
	cands := []Candidate{
		cand("[SubsPlease] Kura no Shiro - 03 (1080p)", eps(3)),
		cand("[Erai-raws] Kura no Shiro - 03 [1080p]", eps(3)),
		cand("[Kulot] Kura no Shiro - 03 [BD 1080p]", eps(3)),
		cand("[AniLibria] Kura no Shiro - 03 [WEBRip 1080p] [RUS Dub]", eps(3)),
	}
	plan := Optimise(p, cands, eps(3), nil)
	if len(plan.Chosen) != 1 || plan.Chosen[0].Index != 2 {
		t.Fatalf("chosen %+v", plan.Chosen)
	}
	if alts := plan.Chosen[0].Alternatives; len(alts) != 2 || alts[0] == 3 || alts[1] == 3 {
		t.Errorf("alternatives %v: the two accepted WEB releases, never the rejected one", alts)
	}
}

func TestProfileDocument(t *testing.T) {
	p := Default()
	if bad := p.Validate(); len(bad) != 0 {
		t.Fatalf("the default profile is not valid: %v", bad)
	}
	doc, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	back, err := ParseProfile(doc)
	if err != nil || !reflect.DeepEqual(back, p) {
		t.Fatalf("round trip: %v\n%+v\n%+v", err, back, p)
	}
	if _, err := ParseProfile([]byte(`{"schema_version":1,"sources":["bd"],"nonsense":1}`)); err == nil {
		t.Error("an unknown field was accepted")
	}
	for field, mutate := range map[string]func(*Profile){
		"schema_version":   func(p *Profile) { p.SchemaVersion = 2 },
		"sources[0]":       func(p *Profile) { p.Sources = []string{"laserdisc"} },
		"resolution":       func(p *Profile) { p.Resolution.Min = 2000 },
		"audio.dual_audio": func(p *Profile) { p.Audio.DualAudio = "maybe" },
		"seadex":           func(p *Profile) { p.SeaDex = "always" },
		"cutoff.source":    func(p *Profile) { p.Cutoff.Source = "other" },
		"size":             func(p *Profile) { p.Size.MinMBPerEpisode = 99999 },
		"uncached":         func(p *Profile) { p.Uncached = "yes" },
	} {
		q := Default()
		mutate(&q)
		if _, ok := q.Validate()[field]; !ok {
			t.Errorf("%s: not reported; got %v", field, q.Validate())
		}
	}
}

// TestLanguageRejections: the default profile (Japanese audio, English
// subtitles, not strict) against real release names. What a name states is
// known and can violate; what it does not state passes.
func TestLanguageRejections(t *testing.T) {
	ignore := func(p *Profile) { p.ForeignRelease = ForeignIgnore }
	cases := []struct {
		title   string
		profile func(*Profile)
		want    []string
	}{
		// The two releases a monitor grabbed on 2026-12-01.
		{"Black Clover E01-170 VOSTFR WEBRIP 720p HDTV", nil, []string{"subtitle_language_missing"}},
		{"Наруто [ТВ-1] / Naruto [01-220] (2002) КПК | P", nil, []string{"foreign_release"}},
		// An inferred language never rejects by itself: without the rule
		// the Cyrillic name passes.
		{"Наруто [ТВ-1] / Naruto [01-220] (2002) КПК | P", ignore, []string{}},
		// With no language requirement there is nothing to be foreign to.
		{"Наруто [ТВ-1] / Naruto [01-220] (2002) КПК | P", func(p *Profile) {
			p.Audio.RequiredLanguages, p.Subtitles.RequiredLanguages = nil, nil
		}, []string{}},
		// A Cyrillic name that states Japanese audio still states no
		// English subtitles; one that states both is taken at its word.
		{"Ковбой Бибоп / Cowboy Bebop [TV][26 из 26][RUS(ext) JAP+Sub][1998 BDRip][1080p]", nil, []string{"foreign_release"}},
		{"Ковбой Бибоп / Cowboy Bebop [BDRip 1080p] [JAP+ENG] [Sub ENG]", nil, []string{}},
		{"Cowboy.Bebop.S01.WEB-DLRip.Пифагор", nil, []string{"foreign_release"}},
		// Stated audio without Japanese.
		{"Cowboy.Bebop.S01.ITA.ENG.1080p.NFRip.AAC.x265-Pir8", nil, []string{"audio_language_missing"}},
		{"Cowboy.Bebop.S01.720p.WEB-DL.DD+5.1.Atmos.H.264.HUN-No1", nil, []string{"audio_language_missing"}},
		{"Cowboy Bebop S01 COMPLETE 1080p ENGLISH-HINDI NF 10bit DDP 5 1 x265 [HashMiner]", nil, []string{"audio_language_missing"}},
		{"Cowboy.Bebop.S01.rus.LostFilm.TV", nil, []string{"audio_language_missing"}},
		{"Cowboy Bebop Saison 1 FRENCH HDTV", nil, []string{"audio_language_missing"}},
		{"Cowboy Bebop S01 German ML AC3 1080p BluRay 10bit x264-Gerdhanse", nil, []string{}}, // "ML": Japanese is taken to be among the tracks
		{"Cowboy Bebop S01 German AC3 1080p BluRay 10bit x264-Gerdhanse", nil, []string{"audio_language_missing"}},
		{"Cowboy Bebop [1080p][BD][x265][10-bit][粤语中字][Cantonese][Remux]", nil, []string{"audio_language_missing", "subtitle_language_missing"}},
		// Stated subtitles without English.
		{"[TheFantastics] Cowboy Bebop - VF VOSTFR (Bluray 10bits x264 1080p DTS) (REPACK)", nil, []string{"subtitle_language_missing"}},
		{"Cowboy Bebop (1998) [S01][Napisy PL][1080p][WEB-DL.H264-zyl]", nil, []string{"subtitle_language_missing"}},
		{"CowBoy Bebop S1E19-22 [DVD5   ITA JAP   sub ITA] Pack 56 [Tntvillage Scambioetico]", nil, []string{"subtitle_language_missing"}},
		{"星际牛仔.Cowboy.Bebop.S01E05.1080p.H265-官方中字.mp4", nil, []string{"subtitle_language_missing"}},
		{"[Skymoon-Raws][One Piece][1141][ViuTV][WEB-RIP][CHT][SRT][1080p][AVC AAC] mkv", nil, []string{"subtitle_language_missing"}},
		{"Cowboy.Bebop.S01E03.HDTV.Subtitulado.Esp.SC.mp4", nil, []string{"subtitle_language_missing"}},
		// Stated and satisfied, or not stated at all.
		{"Cowboy.BeBop.S01.JAPANESE.1080p.BluRay.REMUX.AVC.TrueHD.5.1-NOGRP[rartv]", nil, []string{}},
		{"Cowboy Bebop S01E01-06 BDRip 1080p Ita Jap x265-NAHOM", nil, []string{}},
		{"[Erai-raws] Cowboy Bebop - 01 ~ 26 [1080p][BATCH][Multiple Subtitle] [ENG][POR-BR][SPA-LA][SPA]", nil, []string{}},
		{"[Arid] Cowboy Bebop [Dual-Audio][BDRip 1448x1080 x264 FLAC]", nil, []string{}},
		{"[JySzE] Cowboy Bebop [v3] [ITBD] [1080p] [Complete]", nil, []string{}},
		{"[SubsPlease] The French Dispatch of Anime - 03 (1080p) [ABCD1234].mkv", nil, []string{}},
		{"[ITADAKI] Show - 03 [1080p].mkv", nil, []string{}},
		{"カウボーイビバップ.Cowboy.Bebop.S01.1998.BluRay.1080p.HEVC.10bit.DTS.GOA", nil, []string{}},
		{"[TxxZ&POPGO&MGRT][Cowboy Bebop TV][BDRip][全][1440x1080p x264 Hi10p Flac][MKV]", nil, []string{}},
		// MULTi alone is not a reason.
		{"Cowboy Bebop 1080p CR WEBDL MULTi AAC 2.0 x264 - MateDulce", nil, []string{}},
		{"Cowboy.Bebop.S01E06.Binary.Two-Step.iTALiAN.MULTi.1080p.WEB.x264-MeM.GP.mkv", nil, []string{}},
		// "简繁英字幕" includes English: only the resolution is wrong here.
		{"星际牛仔[杜比视界版本][全10集][简繁英字幕].Cowboy.Bebop.S01.2160p.NF.WEB-DL.DDP.5.1.Atmos.DV.H.265-BlackTV", nil, []string{"resolution_too_high"}},
	}
	for _, c := range cases {
		p := Default()
		if c.profile != nil {
			c.profile(&p)
		}
		if bad := p.Validate(); len(bad) > 0 {
			t.Fatalf("test profile is not valid: %v", bad)
		}
		d := Evaluate(p, cand(c.title, eps(1)))
		if got := codes(d); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s\n   rejections %v, want %v", c.title, got, c.want)
		}
	}
	// The rule is a profile field: a document without it rejects, and only
	// the two values are valid.
	p, err := ParseProfile([]byte(`{"schema_version":1,"sources":["bd"]}`))
	if err != nil || p.ForeignRelease != ForeignReject {
		t.Errorf("a profile without the field: %q, %v", p.ForeignRelease, err)
	}
	p = Default()
	p.ForeignRelease = "penalise"
	if bad := p.Validate(); bad["foreign_release"] == "" {
		t.Error("an unknown foreign_release value is valid")
	}
	// The rejection names its attribute.
	d := Evaluate(Default(), cand("Наруто [ТВ-1] / Naruto [01-220] (2002) КПК | P", eps(1)))
	if len(d.Rejections) != 1 || d.Rejections[0].Attr != "name_script" || d.Rejections[0].Provenance != release.Parsed {
		t.Errorf("rejection %+v", d.Rejections)
	}
}
