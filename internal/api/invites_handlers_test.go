package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/valminhq/valmin/internal/store"
)

// seedTestInstance inserts the minimal row a grant or invite can reference, mirroring
// permissions_test.go's world() helper.
func seedTestInstance(t *testing.T, db *store.DB, id string, basePort int) {
	t.Helper()
	seed(t, db, `INSERT INTO instances (
		id, name, state, data_dir, base_port, server_name, world_name, password,
		crossplay_instance_id, created_at, updated_at
	) VALUES (?, ?, 'stopped', ?, ?, ?, ?, 'v1.k.n.ct', ?, ?, ?)`,
		id, id, "/srv/valmin/instances/"+id, basePort,
		"Server "+id, "World"+id, "cp-"+id, store.Now(), store.Now())
}

func TestIssueAndRedeemInvite(t *testing.T) {
	t.Parallel()
	rt, _, admin := bootstrappedRouter(t)

	issue := send(rt, authenticated(httptest.NewRequest(http.MethodPost, "/api/v1/invites",
		jsonBody(t, map[string]any{})), admin))
	if issue.Code != http.StatusCreated {
		t.Fatalf("issue = %d (%s), want 201", issue.Code, issue.Body)
	}
	var issued struct {
		Token string `json:"token"`
		URL   string `json:"url"`
	}
	decodeInto(t, issue, &issued)
	if issued.Token == "" || issued.URL == "" {
		t.Fatalf("issued = %+v", issued)
	}

	redeem := send(rt, httptest.NewRequest(http.MethodPost, "/api/v1/invites/"+issued.Token+"/redeem",
		jsonBody(t, map[string]string{"username": "newbie", "password": "a-fine-password"})))
	if redeem.Code != http.StatusOK {
		t.Fatalf("redeem = %d (%s), want 200", redeem.Code, redeem.Body)
	}
	if cookieValue(redeem, "valmin_session") == "" {
		t.Error("redeem did not log the new user in")
	}
}

func TestIssueWithAGrant(t *testing.T) {
	t.Parallel()
	rt, db, admin := bootstrappedRouter(t)
	seedTestInstance(t, db, "inst-a", 2456)

	issue := send(rt, authenticated(httptest.NewRequest(http.MethodPost, "/api/v1/invites", jsonBody(t, map[string]any{
		"instance_id": "inst-a", "grant_role": "viewer", "grant_perms": []string{"backups.create"},
	})), admin))
	if issue.Code != http.StatusCreated {
		t.Fatalf("issue = %d (%s)", issue.Code, issue.Body)
	}
	var issued struct{ Token string }
	decodeInto(t, issue, &issued)

	redeem := send(rt, httptest.NewRequest(http.MethodPost, "/api/v1/invites/"+issued.Token+"/redeem",
		jsonBody(t, map[string]string{"username": "newbie", "password": "a-fine-password"})))
	if redeem.Code != http.StatusOK {
		t.Fatalf("redeem = %d (%s)", redeem.Code, redeem.Body)
	}

	member := redeem
	caps := send(rt, authenticated(httptest.NewRequest(http.MethodGet,
		"/api/v1/instances/inst-a/capabilities", http.NoBody), member))
	if caps.Code != http.StatusOK {
		t.Fatalf("capabilities = %d (%s), want the redeemed grant to already be live", caps.Code, caps.Body)
	}
}

// TestIssueForSeveralServers asserts one invite grants its role on every server it names, and
// that a server that does not exist refuses the whole invite.
func TestIssueForSeveralServers(t *testing.T) {
	t.Parallel()
	rt, db, admin := bootstrappedRouter(t)
	seedTestInstance(t, db, "inst-a", 2456)
	seedTestInstance(t, db, "inst-b", 2459)

	bad := send(rt, authenticated(httptest.NewRequest(http.MethodPost, "/api/v1/invites", jsonBody(t, map[string]any{
		"instance_ids": []string{"inst-a", "inst-gone"}, "grant_role": "viewer",
	})), admin))
	if bad.Code != http.StatusUnprocessableEntity || !strings.Contains(bad.Body.String(), "instance_ids") {
		t.Fatalf("issue naming a missing server = %d (%s), want 422 on instance_ids", bad.Code, bad.Body)
	}

	issue := send(rt, authenticated(httptest.NewRequest(http.MethodPost, "/api/v1/invites", jsonBody(t, map[string]any{
		"instance_ids": []string{"inst-a", "inst-b"}, "grant_role": "viewer",
	})), admin))
	if issue.Code != http.StatusCreated {
		t.Fatalf("issue = %d (%s)", issue.Code, issue.Body)
	}
	var issued struct{ Token string }
	decodeInto(t, issue, &issued)

	list := send(rt, authenticated(httptest.NewRequest(http.MethodGet, "/api/v1/invites", http.NoBody), admin))
	if !strings.Contains(list.Body.String(), `"instance_ids":["inst-a","inst-b"]`) {
		t.Errorf("invite list = %s, want both servers in order", list.Body)
	}

	member := send(rt, httptest.NewRequest(http.MethodPost, "/api/v1/invites/"+issued.Token+"/redeem",
		jsonBody(t, map[string]string{"username": "newbie", "password": "a-fine-password"})))
	if member.Code != http.StatusOK {
		t.Fatalf("redeem = %d (%s)", member.Code, member.Body)
	}
	for _, id := range []string{"inst-a", "inst-b"} {
		caps := send(rt, authenticated(httptest.NewRequest(http.MethodGet,
			"/api/v1/instances/"+id+"/capabilities", http.NoBody), member))
		if caps.Code != http.StatusOK {
			t.Errorf("capabilities on %s = %d, want the invite's grant there too", id, caps.Code)
		}
	}
}

// TestIssueRejectsANeverGrantableCapability is 09 §3.3 at the point of request: an invite
// must not be the loophole that smuggles instance.delete into someone's perms.
func TestIssueRejectsANeverGrantableCapability(t *testing.T) {
	t.Parallel()
	rt, db, admin := bootstrappedRouter(t)
	seedTestInstance(t, db, "inst-a", 2456)

	rec := send(rt, authenticated(httptest.NewRequest(http.MethodPost, "/api/v1/invites", jsonBody(t, map[string]any{
		"instance_id": "inst-a", "grant_role": "viewer", "grant_perms": []string{"instance.delete"},
	})), admin))
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422", rec.Code)
	}
}

func TestIssueRejectsAnInstanceWithoutARole(t *testing.T) {
	t.Parallel()
	rt, db, admin := bootstrappedRouter(t)
	seedTestInstance(t, db, "inst-a", 2456)

	rec := send(rt, authenticated(httptest.NewRequest(http.MethodPost, "/api/v1/invites", jsonBody(t, map[string]any{
		"instance_id": "inst-a",
	})), admin))
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422", rec.Code)
	}
}

// TestRedeemInvalidResponsesAreByteIdentical is the anti-enumeration
// criterion: an expired invite and a never-existed code must not be distinguishable.
func TestRedeemInvalidResponsesAreByteIdentical(t *testing.T) {
	t.Parallel()
	rt, _, admin := bootstrappedRouter(t)

	issue := send(rt, authenticated(httptest.NewRequest(http.MethodPost, "/api/v1/invites",
		jsonBody(t, map[string]any{})), admin))
	var issued struct{ Token string }
	decodeInto(t, issue, &issued)

	firstRedeem := send(rt, httptest.NewRequest(http.MethodPost,
		"/api/v1/invites/"+issued.Token+"/redeem",
		jsonBody(t, map[string]string{"username": "first", "password": "a-fine-password"})))
	if firstRedeem.Code != http.StatusOK {
		t.Fatalf("seeding the redeemed invite: %d (%s)", firstRedeem.Code, firstRedeem.Body)
	}

	redeemBody := jsonBody(t, map[string]string{"username": "second", "password": "a-fine-password"})
	alreadyRedeemed := send(rt, httptest.NewRequest(http.MethodPost,
		"/api/v1/invites/"+issued.Token+"/redeem", redeemBody))

	neverExisted := send(rt, httptest.NewRequest(http.MethodPost,
		"/api/v1/invites/totally-made-up-code/redeem",
		jsonBody(t, map[string]string{"username": "third", "password": "a-fine-password"})))

	if alreadyRedeemed.Code != http.StatusGone || neverExisted.Code != http.StatusGone {
		t.Fatalf("status = %d, %d, want 410, 410", alreadyRedeemed.Code, neverExisted.Code)
	}
	strip := func(rec *httptest.ResponseRecorder) string {
		var body map[string]any
		decodeInto(t, rec, &body)
		if e, ok := body["error"].(map[string]any); ok {
			delete(e, "request_id")
		}
		raw, _ := json.Marshal(body)
		return string(raw)
	}
	if strip(alreadyRedeemed) != strip(neverExisted) {
		t.Errorf("responses differ: %s vs %s", strip(alreadyRedeemed), strip(neverExisted))
	}
}

func TestRevokeInvite(t *testing.T) {
	t.Parallel()
	rt, _, admin := bootstrappedRouter(t)
	issue := send(rt, authenticated(httptest.NewRequest(http.MethodPost, "/api/v1/invites",
		jsonBody(t, map[string]any{})), admin))
	var issued struct{ Token string }
	decodeInto(t, issue, &issued)

	list := send(rt, authenticated(httptest.NewRequest(http.MethodGet, "/api/v1/invites", http.NoBody), admin))
	var page struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	decodeInto(t, list, &page)
	if len(page.Items) != 1 {
		t.Fatalf("list has %d invites, want 1", len(page.Items))
	}

	revoke := send(rt, authenticated(httptest.NewRequest(http.MethodDelete,
		"/api/v1/invites/"+page.Items[0].ID, http.NoBody), admin))
	if revoke.Code != http.StatusNoContent {
		t.Fatalf("revoke = %d, want 204", revoke.Code)
	}

	redeem := send(rt, httptest.NewRequest(http.MethodPost, "/api/v1/invites/"+issued.Token+"/redeem",
		jsonBody(t, map[string]string{"username": "x", "password": "a-fine-password"})))
	if redeem.Code != http.StatusGone {
		t.Errorf("redeeming a revoked invite = %d, want 410", redeem.Code)
	}
}

// TestInvitesManageIsNeverGrantable mirrors the users.manage test: a member cannot reach
// any invite-management route, 404 not 403 (D2).
func TestInvitesManageIsNeverGrantable(t *testing.T) {
	t.Parallel()
	rt, _, admin := bootstrappedRouter(t)
	send(rt, authenticated(httptest.NewRequest(http.MethodPost, "/api/v1/users", jsonBody(t, map[string]string{
		"username": "invite-member", "password": "different-password", "role": "member",
	})), admin))
	member := loginAs(t, rt, "invite-member", "different-password")

	rec := send(rt, authenticated(httptest.NewRequest(http.MethodPost, "/api/v1/invites",
		jsonBody(t, map[string]any{})), member))
	if rec.Code != http.StatusNotFound {
		t.Errorf("issue as a member = %d, want 404", rec.Code)
	}
}

func TestInviteResponsesAndAuditsDoNotRetainTokens(t *testing.T) {
	t.Parallel()
	rt, db, admin := bootstrappedRouter(t)
	issue := func() struct{ Token string } {
		t.Helper()
		rec := send(rt, authenticated(httptest.NewRequest(http.MethodPost, "/api/v1/invites",
			jsonBody(t, map[string]any{})), admin))
		if rec.Code != http.StatusCreated {
			t.Fatalf("issue = %d (%s)", rec.Code, rec.Body)
		}
		var issued struct{ Token string }
		decodeInto(t, rec, &issued)
		return issued
	}

	used := issue()
	redeemed := send(rt, httptest.NewRequest(http.MethodPost, "/api/v1/invites/"+used.Token+"/redeem",
		jsonBody(t, map[string]string{"username": "newbie", "password": "member-secret"})))
	if redeemed.Code != http.StatusOK {
		t.Fatalf("redeem = %d (%s)", redeemed.Code, redeemed.Body)
	}
	revoked := issue()
	list := send(rt, authenticated(httptest.NewRequest(http.MethodGet, "/api/v1/invites", http.NoBody), admin))
	if strings.Contains(list.Body.String(), used.Token) || strings.Contains(list.Body.String(), revoked.Token) {
		t.Fatalf("invite list retained a plaintext token: %s", list.Body)
	}
	var page struct {
		Items []struct {
			ID         string  `json:"id"`
			RedeemedAt *string `json:"redeemed_at"`
		} `json:"items"`
	}
	decodeInto(t, list, &page)
	var liveID string
	for _, item := range page.Items {
		if item.RedeemedAt == nil {
			liveID = item.ID
		}
	}
	if liveID == "" {
		t.Fatal("list has no live invite to revoke")
	}
	revoke := send(rt, authenticated(httptest.NewRequest(http.MethodDelete,
		"/api/v1/invites/"+liveID, http.NoBody), admin))
	if revoke.Code != http.StatusNoContent {
		t.Fatalf("revoke = %d (%s)", revoke.Code, revoke.Body)
	}

	rows, err := db.Reader.QueryContext(t.Context(), `
		SELECT action, detail FROM audit_log WHERE action LIKE 'invites.%'`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	counts := map[string]int{}
	var details strings.Builder
	for rows.Next() {
		var action, detail string
		if err := rows.Scan(&action, &detail); err != nil {
			t.Fatal(err)
		}
		counts[action]++
		details.WriteString(detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if counts["invites.issue"] != 2 || counts["invites.redeem"] != 1 || counts["invites.revoke"] != 1 {
		t.Errorf("invite audit counts = %v", counts)
	}
	for _, secret := range []string{used.Token, revoked.Token, "member-secret"} {
		if strings.Contains(details.String(), secret) {
			t.Errorf("invite audit details contain credential %q", secret)
		}
	}
}
