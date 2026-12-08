package planque

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/store"
)

// person adds a device of another person on tenant's account to KIFF, whose
// role allows caps.
func (e *env) person(id, subject string, caps ...string) *fakes.Phone {
	p := fakes.NewPhone()
	p.DeviceID = id
	e.kiff.Devices[id] = fakes.Device{Tenant: tenant, Subject: subject, Platform: "android", Name: "tafs on " + id, Phone: p, Member: true, Capabilities: caps}
	return p
}

// putTrigger keeps a trigger approved by subject, as a subscription's
// approval keeps it, with its index on the account.
func (e *env) putTrigger(g *Grant, id, subject, device string) {
	e.t.Helper()
	ctx := context.Background()
	rec := triggerRecord{Tenant: tenant, Grant: g.ID, Provider: "p_test", ID: id, Active: true,
		Approval: Approval{Subject: subject, DeviceID: device, Fingerprint: device, Message: "m", Body: "b", Signature: "s"}}
	if err := putDoc(ctx, e.kv, store.Item{PK: triggerPK(rec.Provider, id), SK: "-"}, rec, store.Cond{}); err != nil {
		e.t.Fatal(err)
	}
	if err := putDoc(ctx, e.kv, store.Item{PK: tenantPK(tenant), SK: "TRIGGER#" + rec.Provider + "#" + id}, map[string]string{"provider": rec.Provider, "trigger": id}, store.Cond{}); err != nil {
		e.t.Fatal(err)
	}
}

type mineExport struct {
	Format   string          `json:"format"`
	Grants   []grantView     `json:"grants"`
	Triggers []triggerRecord `json:"triggers"`
}

func (e *env) mine(p *fakes.Phone) (int, mineExport, map[string]any) {
	e.t.Helper()
	time.Sleep(1100 * time.Millisecond) // a signed request is told apart by its second
	st, out := e.do("GET", "/v1/accounts/"+tenant+"/export/mine", nil, p, "")
	var ex mineExport
	b, _ := json.Marshal(out)
	_ = json.Unmarshal(b, &ex)
	return st, ex, out
}

// A person's own part of the oversight record: what their own devices
// approved, checkable without planque, and nothing anyone else approved.
// Anyone who may answer a hold reads their own; nobody else reads any.
func TestExportMineIsWhatThePersonSigned(t *testing.T) {
	e := newEnv(t)
	g := e.connect() // approved on the owner's phone
	approver := e.person("dev_approver", "approver", "holds.answer")
	// The owner's trigger was approved on their iPad, the connection on their phone.
	e.putTrigger(g, "tr_owner", "owner", "dev_ipad")
	e.putTrigger(g, "tr_approver", "approver", "dev_approver")

	// The owner: their connection, with an approval that verifies, and their trigger.
	st, ex, out := e.mine(e.phone)
	if st != 200 || ex.Format != "planque.oversight.mine.v1" {
		t.Fatalf("the owner's own: %d %v", st, out)
	}
	if len(ex.Grants) != 1 || ex.Grants[0].ID != g.ID || ex.Grants[0].Approval == nil {
		t.Fatalf("the owner's own connections: %+v", ex.Grants)
	}
	if a := ex.Grants[0].Approval; a.DeviceID != "dev_phone" || !e.phone.Verifies([]byte(a.Message), a.Signature) {
		t.Fatal("the owner's approval doesn't verify with the device it names")
	}
	// Which tafs use it, and which connections share its sign-in, are the
	// account's: not in a person's own part.
	if row := out["grants"].([]any)[0].(map[string]any); row["used_by"] != nil || row["shares_sign_in"] != nil {
		t.Fatalf("a person's own part names the account's tafs or connections: %v", row)
	}
	if out["how_to_verify"] != howToVerify {
		t.Fatal("the owner's own part doesn't say how to check it")
	}
	if len(ex.Triggers) != 1 || ex.Triggers[0].ID != "tr_owner" {
		t.Fatalf("the owner's own triggers: %+v", ex.Triggers)
	}

	// Another person, who may only answer holds: their trigger, not the owner's connection.
	st, ex, out = e.mine(approver)
	if st != 200 {
		t.Fatalf("an approver's own: %d %v", st, out)
	}
	if len(ex.Grants) != 0 || len(ex.Triggers) != 1 || ex.Triggers[0].ID != "tr_approver" {
		t.Fatalf("an approver got another's records: %d connections, triggers %+v", len(ex.Grants), ex.Triggers)
	}

	// A device removed after it approved: what it signed is still its person's.
	removed, _ := e.s.loadGrant(context.Background(), tenant, g.ID)
	removed.Approval.DeviceID, removed.Approval.Fingerprint = "dev_old", "dev_old"
	if err := e.s.saveGrant(context.Background(), removed); err != nil {
		t.Fatal(err)
	}
	e.person("dev_old", "owner", "holds.answer")
	d := e.kiff.Devices["dev_old"]
	d.Revoked = true
	e.kiff.Devices["dev_old"] = d
	if st, ex, _ := e.mine(e.phone); st != 200 || len(ex.Grants) != 1 || ex.Grants[0].Approval.DeviceID != "dev_old" {
		t.Fatalf("an approval by a removed device: %d, %+v", st, ex.Grants)
	}

	// An approval kept before KIFF said whose it was is no one's here.
	old, _ := e.s.loadGrant(context.Background(), tenant, g.ID)
	old.Approval.Subject = ""
	if err := e.s.saveGrant(context.Background(), old); err != nil {
		t.Fatal(err)
	}
	if st, ex, _ := e.mine(e.phone); st != 200 || len(ex.Grants) != 0 {
		t.Fatalf("an approval with no person: %d, %d connections", st, len(ex.Grants))
	}

	// Nobody else: a role that answers no hold, a former member, and no phone at all.
	viewer := e.person("dev_viewer", "viewer", "read")
	if st, _, _ := e.mine(viewer); st != 403 {
		t.Fatalf("a viewer: %d, want 403", st)
	}
	left := e.person("dev_left", "left", "holds.answer")
	d = e.kiff.Devices["dev_left"]
	d.Member = false
	e.kiff.Devices["dev_left"] = d
	if st, _, _ := e.mine(left); st != 403 {
		t.Fatalf("a former member: %d, want 403", st)
	}
	if st, _ := e.do("GET", "/v1/accounts/"+tenant+"/export/mine", nil, nil, "k_setup"); st != 401 {
		t.Fatalf("without a phone: %d, want 401", st)
	}
}

// A device KIFF names no person for gets nothing: not the approvals made
// before KIFF named people, which carry no person either.
func TestExportMineRefusesADeviceWithNoPerson(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	e.putTrigger(g, "tr_before", "", "dev_before") // approved before KIFF named people
	nobody := e.person("dev_nobody", "", "holds.answer")
	st, ex, out := e.mine(nobody)
	if st != 403 || len(ex.Triggers) != 0 || len(ex.Grants) != 0 {
		t.Fatalf("a device with no person: %d %v", st, out)
	}
}
