package attack

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/url"
	"strings"
	"testing"
	"time"
)

var b64 = base64.RawURLEncoding

// device is a phone or a security key, made of code. Every field can be bent.
type device struct {
	key    crypto.Signer
	id     []byte
	site   string
	origin string
	flags  byte
	count  uint32
	cross  bool
	kind   string
}

func newDevice(kind string) *device {
	d := &device{id: make([]byte, 32), site: "localhost", origin: "http://localhost:8300", flags: 0x05}
	rand.Read(d.id)
	switch kind {
	case "ed25519":
		_, k, _ := ed25519.GenerateKey(nil)
		d.key = k
	case "rsa":
		d.key, _ = rsa.GenerateKey(rand.Reader, 2048)
	case "p384":
		d.key, _ = ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	default:
		d.key, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	}
	return d
}

func (d *device) auth(withKey bool) []byte {
	h := sha256.Sum256([]byte(d.site))
	b := append(h[:], d.flags)
	if withKey {
		b[32] |= 0x40
	}
	b = binary.BigEndian.AppendUint32(b, d.count)
	if withKey {
		b = append(b, make([]byte, 16)...)
		b = binary.BigEndian.AppendUint16(b, uint16(len(d.id)))
		b = append(b, d.id...)
		b = append(b, 0xa0) // where the key itself would be, in a form nobody reads
	}
	return b
}

func (d *device) client(kind, challenge string) []byte {
	if d.kind != "" {
		kind = d.kind
	}
	b, _ := json.Marshal(map[string]any{"type": kind, "challenge": challenge, "origin": d.origin, "crossOrigin": d.cross})
	return b
}

func (d *device) added(challenge, label string) string {
	der, _ := x509.MarshalPKIXPublicKey(d.key.Public())
	b, _ := json.Marshal(map[string]string{"client_data": b64.EncodeToString(d.client("webauthn.create", challenge)), "auth_data": b64.EncodeToString(d.auth(true)), "public_key": b64.EncodeToString(der), "label": label})
	return string(b)
}

func (d *device) signed(challenge string) map[string]string {
	auth, client := d.auth(false), d.client("webauthn.get", challenge)
	c := sha256.Sum256(client)
	text := append(bytes.Clone(auth), c[:]...)
	var sig []byte
	if _, ok := d.key.(ed25519.PrivateKey); ok {
		sig, _ = d.key.Sign(rand.Reader, text, crypto.Hash(0))
	} else {
		sum := sha256.Sum256(text)
		sig, _ = d.key.Sign(rand.Reader, sum[:], crypto.SHA256)
	}
	return map[string]string{"id": b64.EncodeToString(d.id), "client_data": b64.EncodeToString(client), "auth_data": b64.EncodeToString(auth), "signature": b64.EncodeToString(sig), "next": "/account"}
}

func (b *browser) challenge(at, body string) string {
	b.o.t.Helper()
	r := b.data("POST", b.o.hub+at, body)
	var x struct {
		Challenge string `json:"challenge"`
	}
	if json.Unmarshal([]byte(r.body), &x); r.code != 200 || x.Challenge == "" {
		b.o.t.Fatalf("no challenge: %d %s", r.code, r.body)
	}
	return x.Challenge
}

func (b *browser) with(d *device, change func(map[string]string)) reply {
	b.o.t.Helper()
	m := d.signed(b.challenge("/passkey/start", "{}"))
	if change != nil {
		change(m)
	}
	body, _ := json.Marshal(m)
	return b.data("POST", b.o.hub+"/passkey/signin", string(body))
}

func named(t *testing.T) *office {
	o := open(t)
	o.d.Hub = "http://localhost:8300" // browsers allow passkeys only where there is a name
	return o
}

func (b *browser) add(d *device, label string) reply {
	b.o.t.Helper()
	return b.data("POST", b.o.hub+"/account/passkey", d.added(b.challenge("/account/passkey/start", "{}"), label))
}

func TestPasskeys(t *testing.T) {
	o := named(t)
	b := o.in("biller")
	for _, kind := range []string{"p256", "ed25519", "rsa"} {
		d := newDevice(kind)
		want(t, kind+" is added", b.add(d, kind), 200)
		n := o.browser()
		want(t, kind+" signs in", n.with(d, nil), 200, `"next":"/account"`)
		want(t, "and it is really them", n.page(o.hub+"/"), 200, "Hello, The biller")
		want(t, "and counts as a code typed lately", n.form(o.hub+"/account", url.Values{"do": {"spares"}}), 200, "Save your spare codes")
	}
	want(t, "the list", b.page(o.hub+"/account"), 200, "ed25519", "Last used")

	d := newDevice("p256")
	want(t, "the good one", b.add(d, "good"), 200)
	want(t, "the same key again", b.add(d, "good"), 400, "already here")
	bend := func(f func(*device)) *device { x := *d; f(&x); return &x }
	for name, x := range map[string]*device{
		"a page that imitates the sign-in":   bend(func(d *device) { d.origin = "http://localhost.evil.example" }),
		"the same name on another port":      bend(func(d *device) { d.origin = "http://localhost:9999" }),
		"a key for another site":             bend(func(d *device) { d.site = "evil.example" }),
		"nobody there":                       bend(func(d *device) { d.flags = 0x04 }),
		"no finger, face or PIN":             bend(func(d *device) { d.flags = 0x01 }),
		"a frame inside another site":        bend(func(d *device) { d.cross = true }),
		"an answer made for adding":          bend(func(d *device) { d.kind = "webauthn.create" }),
		"someone else's key under that name": bend(func(d *device) { d.key = newDevice("p256").key }),
		"a key nobody added":                 newDevice("p256"),
	} {
		n := o.browser()
		want(t, name, n.with(x, nil), 403, "did not work")
		if r := n.page(o.hub + "/"); !strings.Contains(r.at.Path, "/signin") {
			t.Errorf("%s got in", name)
		}
	}
	other := newDevice("p256")
	want(t, "the manager's own", o.in("manager").add(other, "theirs"), 200)
	flip := func(field string) func(map[string]string) {
		return func(m map[string]string) {
			x, _ := b64.DecodeString(m[field])
			x[len(x)-1] ^= 1
			m[field] = b64.EncodeToString(x)
		}
	}
	for name, f := range map[string]func(map[string]string){
		"a changed signature": flip("signature"), "a changed count": flip("auth_data"), "no signature": func(m map[string]string) { m["signature"] = "" },
		"not even letters": func(m map[string]string) { m["signature"] = "%%%" }, "a short answer": func(m map[string]string) { m["auth_data"] = "AAAA" },
		"another person's name on it": func(m map[string]string) { m["id"] = b64.EncodeToString(other.id) },
	} {
		want(t, name, o.browser().with(d, f), 403, "did not work")
	}

	// A number is signed once, soon, and by the one it was made for.
	n := o.browser()
	c := n.challenge("/passkey/start", "{}")
	body, _ := json.Marshal(d.signed(c))
	want(t, "once", n.data("POST", o.hub+"/passkey/signin", string(body)), 200)
	want(t, "the same answer twice", o.browser().data("POST", o.hub+"/passkey/signin", string(body)), 403)
	c = n.challenge("/passkey/start", "{}")
	o.wait(6 * time.Minute)
	body, _ = json.Marshal(d.signed(c))
	want(t, "an old number", o.browser().data("POST", o.hub+"/passkey/signin", string(body)), 403)
	body, _ = json.Marshal(d.signed(b64.EncodeToString(make([]byte, 32))))
	want(t, "a number we never made", o.browser().data("POST", o.hub+"/passkey/signin", string(body)), 403)
	want(t, "from another web site", o.browser().do("POST", o.hub+"/passkey/signin", string(body), "Sec-Fetch-Site", "cross-site", "Content-Type", "application/json"), 403, "another web site")
}

func TestAddingAPasskey(t *testing.T) {
	o := named(t)
	b := o.in("biller")
	want(t, "signed out", o.browser().data("POST", o.hub+"/account/passkey/start", "{}"), 401)
	o.wait(11 * time.Minute)
	want(t, "without a code typed lately", b.data("POST", o.hub+"/account/passkey/start", "{}"), 403)
	want(t, "with a wrong one", b.data("POST", o.hub+"/account/passkey/start", `{"code":"000000"}`), 403, "did not work")
	c := b.challenge("/account/passkey/start", `{"code":"`+o.code("biller")+`"}`)
	d := newDevice("p256")
	want(t, "with someone else's number", o.in("manager").data("POST", o.hub+"/account/passkey", d.added(c, "x")), 403)
	want(t, "with a sign-in number", b.data("POST", o.hub+"/account/passkey", d.added(b.challenge("/passkey/start", "{}"), "x")), 403)
	x := newDevice("p256")
	x.origin = "http://evil.example"
	want(t, "from another site", b.data("POST", o.hub+"/account/passkey", x.added(b.challenge("/account/passkey/start", "{}"), "x")), 403)
	want(t, "a kind that was not asked for", b.add(newDevice("p384"), "x"), 403)
	want(t, "with a name that is a page", b.data("POST", o.hub+"/account/passkey", d.added(c, `<img src=x onerror=alert(1)>`)), 200)
	if r := b.page(o.hub + "/account"); r.has("<img src=x") || !r.has("&lt;img src=x") {
		t.Error("the name was not written as text")
	}
	letters, err := o.d.Letters(t.Context(), "biller@sample.example", 5)
	if err != nil || len(letters) == 0 || !strings.Contains(letters[0].Subject, "passkey") {
		t.Errorf("no letter told them: %v %v", letters, err)
	}
	for i := range 9 {
		want(t, "up to ten", b.add(newDevice("p256"), string(rune('a'+i))), 200)
	}
	want(t, "an eleventh", b.add(newDevice("p256"), "k"), 400, "10 passkeys")

	theirs := newDevice("p256")
	m := o.in("manager")
	want(t, "the manager's", m.add(theirs, "theirs"), 200)
	take := func(d *device) url.Values { return url.Values{"do": {"passkey"}, "id": {b64.EncodeToString(d.id)}} }
	want(t, "taking out someone else's", b.form(o.hub+"/account", take(theirs)), 400, "no such passkey")
	want(t, "their own", b.form(o.hub+"/account", take(d)), 200, "no longer works")
	want(t, "and it does not sign in any more", o.browser().with(d, nil), 403)
	want(t, "the manager's still does", o.browser().with(theirs, nil), 200)
}

func TestPasskeysOfSomeoneWhoLeaves(t *testing.T) {
	o := named(t)
	b, d := o.in("dispatcher"), newDevice("p256")
	want(t, "added", b.add(d, "phone"), 200)
	d.count = 7
	want(t, "a device that counts", o.browser().with(d, nil), 200)
	d.count = 7
	want(t, "the same count again: there is a copy", o.browser().with(d, nil), 403)
	d.count = 9
	want(t, "and then neither works", o.browser().with(d, nil), 403)
	letters, err := o.d.Letters(t.Context(), "owner@sample.example", 5)
	if err != nil || len(letters) == 0 || !strings.Contains(letters[0].Subject, "copied") {
		t.Errorf("the owners were not told: %v %v", letters, err)
	}
	e := newDevice("p256")
	want(t, "a new one", b.add(e, "phone"), 200)
	who, err := o.d.Session(t.Context(), token(o.in("owner"), o), true)
	if err != nil {
		t.Fatal(err)
	}
	if err := o.d.Remove(t.Context(), who, "dispatcher"); err != nil {
		t.Fatal(err)
	}
	want(t, "after they are removed", o.browser().with(e, nil), 403)
	var left int
	if o.d.DB.QueryRow(t.Context(), "SELECT count(*) FROM passkeys").Scan(&left); left != 0 {
		t.Errorf("%d passkeys are left", left)
	}
}

func TestPasskeysNeedAName(t *testing.T) {
	o := open(t)
	for hub, site := range map[string]string{"http://127.0.0.1:8300": "", "https://10.0.0.8": "", "http://signin.example.com": "", "https://signin.example.com": "signin.example.com", "http://localhost:8300": "localhost"} {
		if o.d.Hub = hub; o.d.PasskeySite() != site {
			t.Errorf("%s gives %q", hub, o.d.PasskeySite())
		}
	}
	o.d.Hub = "http://127.0.0.1:8300"
	want(t, "no number is made", o.browser().data("POST", o.hub+"/passkey/start", "{}"), 404)
	if o.browser().page(o.hub + "/signin").has("Use a passkey") {
		t.Error("a button that cannot work is shown")
	}
}

// token is the cookie of someone's sign-in.
func token(b *browser, o *office) string {
	u, _ := url.Parse(o.hub)
	for _, c := range b.c.Jar.Cookies(u) {
		if c.Name == "lm_in" {
			return c.Value
		}
	}
	return ""
}

func TestOneBrowserSignsAnotherOut(t *testing.T) {
	o := open(t)
	a, b, m := o.in("biller"), o.in("biller"), o.in("manager")
	id := func(x *browser) string {
		who, err := o.d.Session(t.Context(), token(x, o), true)
		if err != nil {
			t.Fatal(err)
		}
		return who.SessionID
	}
	f := func(x *browser) url.Values { return url.Values{"do": {"browser"}, "id": {id(x)}} }
	want(t, "the list", a.page(o.hub+"/account"), 200, "this one", id(b))
	if a.page(o.hub + "/account").has(id(m)) {
		t.Error("someone else's browser is in the list")
	}
	want(t, "someone else's", a.form(o.hub+"/account", f(m)), 400, "signed out already")
	want(t, "they are still in", m.page(o.hub+"/"), 200, "Hello, The manager")
	want(t, "their own other one", a.form(o.hub+"/account", f(b)), 200, "is signed out")
	if r := b.page(o.hub + "/"); !strings.Contains(r.at.Path, "/signin") {
		t.Error("the other browser is still in")
	}
	want(t, "and this one stays", a.page(o.hub+"/"), 200, "Hello, The biller")
}
