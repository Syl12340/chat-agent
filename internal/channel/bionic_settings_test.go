package channel

import (
	"os"
	"path/filepath"
	"testing"
)

func privateScope() BionicScope {
	return BionicScope{Platform: "onebot-v11", AccountID: "10001", ConversationKind: "private", ConversationID: "20002"}
}

func groupScope() BionicScope {
	return BionicScope{Platform: "onebot-v11", AccountID: "10001", ConversationKind: "group", ConversationID: "50005"}
}

func TestBionicDefaultsDifferByAudience(t *testing.T) {
	settings, err := OpenBionicSettings(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	private := settings.Get(privateScope())
	if !private.ProactiveCare || !private.Voice || !private.Coalesce {
		t.Fatalf("private defaults = %+v", private)
	}
	group := settings.Get(groupScope())
	if group.ProactiveCare {
		t.Fatal("a group must not start conversations on its own by default")
	}
	if !group.GroupLurk || !group.Stickers {
		t.Fatalf("group defaults = %+v", group)
	}
}

func TestBionicSettingsSurviveRestart(t *testing.T) {
	dir := t.TempDir()
	settings, err := OpenBionicSettings(dir)
	if err != nil {
		t.Fatal(err)
	}
	features := groupScope()
	_ = features
	want := BionicFeatures{Coalesce: true, ChunkPacing: false, GroupLurk: false, Stickers: true, Voice: true}
	if err := settings.Set(groupScope(), want); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenBionicSettings(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := reopened.Get(groupScope()); got != want {
		t.Fatalf("reopened = %+v, want %+v", got, want)
	}
	// The private chat was never configured, so it still inherits defaults.
	if got := reopened.Get(privateScope()); !got.ProactiveCare {
		t.Fatalf("unconfigured private chat lost its defaults: %+v", got)
	}
	if scopes := reopened.Scopes(); len(scopes) != 1 || scopes[0] != groupScope() {
		t.Fatalf("scopes = %+v", scopes)
	}
}

func TestBionicSettingsResetReturnsToDefaults(t *testing.T) {
	dir := t.TempDir()
	settings, _ := OpenBionicSettings(dir)
	if err := settings.Set(groupScope(), BionicFeatures{GroupLurk: false}); err != nil {
		t.Fatal(err)
	}
	if err := settings.Reset(groupScope()); err != nil {
		t.Fatal(err)
	}
	if got := settings.Get(groupScope()); !got.GroupLurk {
		t.Fatalf("reset should restore the default: %+v", got)
	}
	reopened, _ := OpenBionicSettings(dir)
	if scopes := reopened.Scopes(); len(scopes) != 0 {
		t.Fatalf("reset should leave nothing stored: %+v", scopes)
	}
}

func TestBionicSettingsRejectInvalidScope(t *testing.T) {
	settings, _ := OpenBionicSettings(t.TempDir())
	for _, scope := range []BionicScope{
		{Platform: "onebot-v11", AccountID: "10001", ConversationKind: "forum", ConversationID: "x"},
		{Platform: "", AccountID: "10001", ConversationKind: "group", ConversationID: "x"},
		{Platform: "onebot-v11", AccountID: "10001", ConversationKind: "group", ConversationID: ""},
		{Platform: "a|b", AccountID: "10001", ConversationKind: "group", ConversationID: "x"},
	} {
		if err := settings.Set(scope, BionicFeatures{}); err == nil {
			t.Errorf("scope %+v should be rejected", scope)
		}
	}
}

func TestBionicSettingsRejectsCorruptFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "bionic.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenBionicSettings(dir); err == nil {
		t.Fatal("a corrupt settings file must be reported, not silently ignored")
	}
}

func TestBionicSettingsRejectsKeyScopeMismatch(t *testing.T) {
	dir := t.TempDir()
	body := `{"version":1,"items":{"onebot-v11|10001|group|50005":{"group_lurk":false}},"scopes":{"onebot-v11|10001|group|99999":{"platform":"onebot-v11","account_id":"10001","conversation_kind":"group","conversation_id":"99999"}}}`
	if err := os.WriteFile(filepath.Join(dir, "bionic.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenBionicSettings(dir); err == nil {
		t.Fatal("a key that disagrees with its scope must be rejected")
	}
}

func TestNilBionicSettingsAnswersDefaults(t *testing.T) {
	var settings *BionicSettings
	if got := settings.Get(groupScope()); !got.GroupLurk {
		t.Fatalf("nil settings = %+v", got)
	}
	if settings.Scopes() != nil {
		t.Fatal("nil settings has no scopes")
	}
}
