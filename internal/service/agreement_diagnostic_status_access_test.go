package service

import (
	"errors"
	"os"
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
)

func newLegacyDecisionFixture(t *testing.T) AgreementStore {
	t.Helper()
	raw, err := os.ReadFile("testdata/diagnostic-v1.0.txt")
	if err != nil {
		t.Fatal(err)
	}
	return newDecisionFixtureWithTemplate(t, entity.AgreementContent{Version: "v1.0", Summary: approvedDiagnosticAgreementSummary, Body: string(raw)})
}

func statusReviewFixture(t *testing.T) entity.AgreementContent {
	t.Helper()
	b, err := os.ReadFile("testdata/d04-v1.1-review.txt")
	if err != nil {
		t.Fatal(err)
	}
	if len(b) != 5108 || AgreementContentHash(string(b)) != "e9c967cd8432aa719b6f3055548dbd7ec16055b54180ce7198813ba98dfd35d9" {
		t.Fatal("fixture must be the exact TikuDoc v1.1 review text")
	}
	return entity.AgreementContent{Version: "v1.1", Summary: "用户协议与必要运行日志告知", Body: string(b)}
}

func TestExactV11CurrentConsentPreservesReceiptCapability(t *testing.T) {
	for _, tt := range []struct {
		name   string
		change bool
		want   error
	}{
		{name: "exact version and body"},
		{name: "same version different body", change: true, want: ErrDiagnosticConsent},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newLegacyDecisionFixture(t)
			owner := decisionFixtureOwner(t, s.DB, "receipt-fixture")
			_, c := decisionFixtureDevice(t, s, owner)
			if _, err := s.Accept(c, "v1.0"); err != nil {
				t.Fatal(err)
			}
			draft := statusReviewFixture(t)
			if tt.change {
				draft.Body += "。"
				seedHistoricalStatusRelease(t, s, draft)
			} else {
				decisionFixturePublish(t, s, draft)
			}
			calls := 0
			cb := func(owner int32) error {
				if owner < 1 {
					t.Fatal("missing authenticated owner")
				}
				calls++
				return nil
			}
			if err := s.WithDiagnosticConsent(c, cb); !errors.Is(err, ErrDiagnosticConsent) || calls != 0 {
				t.Fatalf("old v1.0 receipt granted after current publication: %v, %d", err, calls)
			}
			if _, err := s.Accept(c, draft.Version); err != nil {
				t.Fatal(err)
			}
			if err := s.WithDiagnosticConsent(c, cb); !errors.Is(err, tt.want) {
				t.Fatalf("v1.1 receipt result: got %v want %v", err, tt.want)
			}
			if (tt.want == nil && calls != 1) || (tt.want != nil && calls != 0) {
				t.Fatalf("unexpected invocation count %d", calls)
			}
		})
	}
}

func TestDiagnosticStatusRequiresReviewedCurrentExplicitOwnerDecision(t *testing.T) {
	s := newLegacyDecisionFixture(t)
	owner := decisionFixtureOwner(t, s.DB, "status-owner")
	foreign := decisionFixtureOwner(t, s.DB, "status-foreign")
	dev, active := decisionFixtureDevice(t, s, owner)
	_, legacy := decisionFixtureDevice(t, s, owner)
	_, anonymous := decisionFixtureDevice(t, s, "")
	calls := 0
	cb := func(owner int32, id string) error {
		if owner < 1 || id != dev.ID {
			t.Fatalf("proof did not derive the installation and owner: %d %q", owner, id)
		}
		calls++
		return nil
	}
	check := func(name string, c AgreementCredentials, want error, count int) {
		t.Helper()
		if err := s.WithDiagnosticStatusConsent(c, cb); !errors.Is(err, want) || calls != count {
			t.Fatalf("%s: err=%v (want %v), calls=%d (want %d)", name, err, want, calls, count)
		}
	}
	accept := func(c AgreementCredentials, requestID string) AgreementDecisionState {
		t.Helper()
		st, err := s.DecisionStatus(c)
		if err != nil {
			t.Fatal(err)
		}
		st, err = s.ApplyDecision(c, decisionAction(st, "accept", requestID))
		if err != nil || !st.Accepted {
			t.Fatalf("explicit fixture accept: %+v %v", st, err)
		}
		return st
	}

	accept(active, decisionFirst)
	check("v1.0 has receipt capability only", active, ErrDiagnosticConsent, 0)
	if err := s.WithDiagnosticConsent(active, func(int32) error { return nil }); err != nil {
		t.Fatalf("v1.0 receipt behavior changed: %v", err)
	}
	draft := statusReviewFixture(t)
	decisionFixturePublish(t, s, draft)
	check("v1.0 decision is stale", active, ErrDiagnosticConsent, 0)
	if _, err := s.Accept(legacy, draft.Version); err != nil {
		t.Fatal(err)
	}
	check("version-only v1.1 receipt cannot grant new fields", legacy, ErrDiagnosticConsent, 0)

	accept(anonymous, decisionFirst)
	anonymous.Authorization = owner
	check("anonymous v1.1 decision cannot grant new fields after supplying a key", anonymous, ErrDiagnosticConsent, 0)
	state := accept(active, decisionSecond)
	check("exact accepted release", active, nil, 1)
	wrong := active
	wrong.Authorization = foreign
	check("foreign owner", wrong, ErrAgreementProof, 1)
	wrong = active
	wrong.Secret = dev.ID
	check("public installation ID is not proof", wrong, ErrAgreementProof, 1)
	if _, err := s.ApplyDecision(active, decisionAction(state, "withdraw", decisionThird)); err != nil {
		t.Fatal(err)
	}
	check("withdrawn consent", active, ErrDiagnosticConsent, 1)
}

func TestDiagnosticStatusReservedReleaseIsExactAndContactOptional(t *testing.T) {
	s := newLegacyDecisionFixture(t)
	tpl := statusReviewFixture(t)
	bad := tpl
	bad.Body += "。"
	d, err := s.SaveDraft(0, 0, bad)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Publish(d.ID, d.Revision); !errors.Is(err, ErrAgreementInput) {
		t.Fatalf("modified body for reserved v1.1: %v", err)
	}
	bad = tpl
	bad.Summary += "。"
	d, err = s.SaveDraft(0, 0, bad)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Publish(d.ID, d.Revision); !errors.Is(err, ErrAgreementInput) {
		t.Fatalf("modified title for reserved v1.1: %v", err)
	}
	r, err := s.Current()
	if err != nil || r.Version != "v1.0" {
		t.Fatalf("invalid draft changed publication: %+v %v", r, err)
	}
	// The new optional-contact policy applies to both published versions; it
	// never replaces the exact notice, explicit publication, or consent checks.
	if _, err := s.SetPublicContacts(AgreementContacts{Channels: []AgreementContact{}}); err != nil {
		t.Fatalf("enabled v1.0 must permit clearing contacts: %v", err)
	}
	d, err = s.SaveDraft(0, 0, tpl)
	if err != nil {
		t.Fatal(err)
	}
	release, err := s.Publish(d.ID, d.Revision)
	if err != nil || release.Version != tpl.Version || release.Body != tpl.Body || release.Summary != tpl.Summary {
		t.Fatalf("explicit exact v1.1 publish with optional channels: %v", err)
	}
	contacts, err := s.PublicContacts()
	if err != nil || len(contacts.Channels) != 0 {
		t.Fatalf("explicit publication silently created contacts: %v", err)
	}
	if _, err := s.SetPublicContacts(AgreementContacts{Channels: []AgreementContact{{Kind: "email", Value: "fixture@example.invalid"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetPublicContacts(AgreementContacts{Channels: []AgreementContact{}}); err != nil {
		t.Fatalf("active exact v1.1 must permit clearing optional contacts: %v", err)
	}
	if IsApprovedDiagnosticAgreement(tpl.Version, AgreementContentHash(tpl.Body)) {
		t.Fatal("status notice matched the default notice")
	}
}

// Historical servers could publish a non-reviewed v1.1. Simulate such a
// release to verify upgrading the binary doesn't authorize existing bad data.
func seedHistoricalStatusRelease(t *testing.T, s AgreementStore, content entity.AgreementContent) {
	t.Helper()
	legacy := entity.AgreementRelease{
		DraftID: 100, Revision: 1, Version: content.Version, Summary: content.Summary,
		Body: content.Body, PublishedAt: time.Now().UTC(),
	}
	if err := s.DB.Create(&legacy).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Model(&entity.AgreementHead{}).Where("id = ?", 1).
		Update("release_id", legacy.ID).Error; err != nil {
		t.Fatal(err)
	}
}

func TestDiagnosticStatusRejectsHistoricalV11WithUnreviewedContent(t *testing.T) {
	for _, name := range []string{"body", "title"} {
		t.Run(name, func(t *testing.T) {
			s := newLegacyDecisionFixture(t)
			draft := statusReviewFixture(t)
			if name == "body" {
				draft.Body += "。"
			} else {
				draft.Summary += "。"
			}
			seedHistoricalStatusRelease(t, s, draft)
			_, c := decisionFixtureDevice(t, s, decisionFixtureOwner(t, s.DB, "modified-"+name))
			state, err := s.DecisionStatus(c)
			if err != nil {
				t.Fatal(err)
			}
			state, err = s.ApplyDecision(c, decisionAction(state, "accept", decisionFirst))
			if err != nil || !state.Accepted {
				t.Fatalf("explicit fixture accept: %+v %v", state, err)
			}
			if err := s.WithDiagnosticStatusConsent(c, func(int32, string) error {
				t.Fatal("unreviewed release invoked D04 callback")
				return nil
			}); !errors.Is(err, ErrDiagnosticConsent) {
				t.Fatalf("D04 from unreviewed release: %v", err)
			}
		})
	}
}

func TestConfigurableRetentionRequiresFreshExactConsent(t *testing.T) {
	s := newLegacyDecisionFixture(t)
	_, c := decisionFixtureDevice(t, s, decisionFixtureOwner(t, s.DB, "retention-owner"))
	if _, err := s.Accept(c, "v1.0"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("testdata/diagnostic-v1.2-retention.txt")
	if err != nil {
		t.Fatal(err)
	}
	for _, tpl := range []entity.AgreementContent{
		{Version: "v1.2-retention", Summary: approvedDiagnosticAgreementSummary, Body: string(raw)},
		ApprovedDiagnosticAgreementTemplate(),
	} {
		if !isDiagnosticReceiptAgreement(tpl.Version, AgreementContentHash(tpl.Body)) || isDiagnosticReceiptAgreement(tpl.Version, AgreementContentHash(tpl.Body+"!")) {
			t.Fatal("unexpected digest")
		}
		decisionFixturePublish(t, s, tpl)
		cb := func(int32) error { return nil }
		if err := s.WithDiagnosticConsent(c, cb); !errors.Is(err, ErrDiagnosticConsent) {
			t.Fatalf("reused old consent %v", err)
		}
		if _, err := s.Accept(c, tpl.Version); err != nil {
			t.Fatal(err)
		}
		if err := s.WithDiagnosticConsent(c, cb); err != nil {
			t.Fatal(err)
		}
		if err := s.WithDiagnosticStatusConsent(c, func(int32, string) error { return nil }); !errors.Is(err, ErrDiagnosticConsent) {
			t.Fatal("template must not opt into D04", err)
		}
	}
}

func TestExtensionNoticeRequiresExactVersionAndHash(t *testing.T) {
	const latest = "v1.3-extension"
	const previous = "v1.2-retention"
	const hash = "2fea41dd85cd09aa84eb89a163a13c48b37eade993ecff7bcedfb11379fcdf94"
	const old = "5375c27baf3a133e59e9f00e2b636dfb4474d8e258106fb1e67f3db7c2e26567"
	if !isDiagnosticReceiptAgreement(latest, hash) || !isDiagnosticReceiptAgreement(previous, old) ||
		isDiagnosticReceiptAgreement(latest, old) || isDiagnosticReceiptAgreement(previous, hash) ||
		isDiagnosticStatusAgreement(latest, hash) || isDiagnosticStatusAgreement(previous, old) ||
		isReservedDiagnosticAgreementVersion("v1.3") {
		t.Fatal("version or hash isolation failed")
	}
}

func TestDiagnosticNoticesRejectChangedSummaryAfterDefaultUpgrade(t *testing.T) {
	previous, err := os.ReadFile("testdata/diagnostic-v1.2-retention.txt")
	if err != nil {
		t.Fatal(err)
	}
	for _, tpl := range []entity.AgreementContent{
		{Version: "v1.2-retention", Summary: approvedDiagnosticAgreementSummary, Body: string(previous)},
		ApprovedDiagnosticAgreementTemplate(),
	} {
		t.Run(tpl.Version, func(t *testing.T) {
			s := newLegacyDecisionFixture(t)
			tpl.Summary = "different summary"
			seedHistoricalStatusRelease(t, s, tpl)
			_, c := decisionFixtureDevice(t, s, decisionFixtureOwner(t, s.DB, "summary-owner"))
			if _, err := s.Accept(c, tpl.Version); err != nil {
				t.Fatal(err)
			}
			if err := s.WithDiagnosticConsent(c, func(int32) error {
				t.Fatal("unexpected diagnostic grant")
				return nil
			}); !errors.Is(err, ErrDiagnosticConsent) {
				t.Fatalf("expected rejection of wrong summary: %v", err)
			}
			release, err := s.Current()
			if err != nil || examDiagnosticConsentRelease(release) {
				t.Fatalf("invalid summary recognized for exam consent: %v", err)
			}
		})
	}
}
