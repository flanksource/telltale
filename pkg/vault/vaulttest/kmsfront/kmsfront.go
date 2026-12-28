// Package kmsfront stands in for AWS KMS and Google Cloud KMS, with keys that really
// sign and encrypt.
package kmsfront

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"hash/crc32"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
)

// Account is whose keys those of AWS are.
const Account = "111111111111"

// Key is one that somebody made, or that Add put there.
type Key struct {
	ID string
	// Usage and Spec are as the cloud calls them: KeyUsage and KeySpec, or purpose and
	// algorithm.
	Usage, Spec string
	Level       string
	// Policy is what the key was made with, or got later.
	Policy json.RawMessage
	signer crypto.Signer
}

// Front has both services at one address.
type Front struct {
	URL string

	mu    sync.Mutex
	keys  map[string]*Key
	names map[string]string
	rings map[string]bool
	calls []string
	// refuse is an operation that nobody may do.
	refuse map[string]string
}

// New starts one, which ends with Close.
func New() (*Front, func()) {
	f := &Front{keys: map[string]*Key{}, names: map[string]string{}, rings: map[string]bool{}, refuse: map[string]string{}}
	server := httptest.NewServer(f)
	f.URL = server.URL
	return f, server.Close
}

// Refuse has an operation fail with a code from now on. Without a code it works again.
func (f *Front) Refuse(operation, code string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.refuse[operation] = code; code == "" {
		delete(f.refuse, operation)
	}
}

// Calls are the operations since the last time that somebody asked.
func (f *Front) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	calls := f.calls
	f.calls = nil
	return calls
}

// Key gives one by its ID, name or alias.
func (f *Front) Key(id string) *Key {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.find(id)
}

// Add makes a key of AWS under an ID.
func (f *Front) Add(id, usage, spec string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.add(&Key{ID: id, Usage: usage, Spec: spec})
}

func (f *Front) find(id string) *Key {
	if at := strings.LastIndex(id, ":key/"); at >= 0 {
		id = id[at+len(":key/"):]
	}
	if target := f.names[id]; target != "" {
		id = target
	}
	return f.keys[id]
}

func (f *Front) add(key *Key) (err error) {
	switch key.Spec {
	case "ECC_NIST_P256", "EC_SIGN_P256_SHA256":
		key.signer, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	case "ECC_NIST_P384":
		key.signer, err = ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	case "RSA_2048", "RSA_SIGN_PKCS1_2048_SHA256":
		key.signer, err = rsa.GenerateKey(rand.Reader, 2048)
	}
	f.keys[key.ID] = key
	return err
}

func (f *Front) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if target, ok := strings.CutPrefix(r.Header.Get("X-Amz-Target"), "TrentService."); ok {
		f.aws(w, r, target)
		return
	}
	if r.Method == http.MethodPost && r.Header.Get("X-Amz-Date") != "" {
		// Only STS is left, for GetCallerIdentity.
		w.Header().Set("Content-Type", "text/xml")
		_, _ = fmt.Fprintf(w, `<GetCallerIdentityResponse><GetCallerIdentityResult><Account>%s</Account><Arn>arn:aws:iam::%s:user/admin</Arn><UserId>A</UserId></GetCallerIdentityResult></GetCallerIdentityResponse>`, Account, Account)
		return
	}
	f.gcp(w, r)
}

func reply(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}

type awsInput struct {
	KeyID          string `json:"KeyId"`
	TargetKeyID    string `json:"TargetKeyId"`
	AliasName      string
	KeyUsage       string
	KeySpec        string
	Policy         string
	Message        []byte
	Plaintext      []byte
	CiphertextBlob []byte
}

func (f *Front) aws(w http.ResponseWriter, r *http.Request, operation string) {
	f.calls = append(f.calls, operation)
	fail := func(code, message string) {
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{"__type": code, "message": message})
	}
	if code := f.refuse[operation]; code != "" {
		fail(code, "not allowed to "+operation)
		return
	}
	var in awsInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		fail("ValidationException", err.Error())
		return
	}
	if operation == "CreateKey" {
		key := &Key{ID: fmt.Sprintf("00000000-0000-0000-0000-%012d", len(f.keys)+1), Usage: in.KeyUsage, Spec: in.KeySpec, Policy: json.RawMessage(in.Policy)}
		if err := f.add(key); err != nil {
			fail("ValidationException", err.Error())
			return
		}
		reply(w, map[string]any{"KeyMetadata": key.metadata()})
		return
	}
	if operation == "CreateAlias" {
		if f.names[in.AliasName] != "" {
			fail("AlreadyExistsException", in.AliasName)
			return
		}
		f.names[in.AliasName] = in.TargetKeyID
		reply(w, struct{}{})
		return
	}
	if operation == "Decrypt" && in.KeyID == "" {
		in.KeyID, _, _ = strings.Cut(string(in.CiphertextBlob), "\n")
	}
	key := f.find(in.KeyID)
	if key == nil {
		fail("NotFoundException", in.KeyID)
		return
	}
	switch operation {
	case "DescribeKey":
		reply(w, map[string]any{"KeyMetadata": key.metadata()})
	case "ScheduleKeyDeletion":
		delete(f.keys, key.ID)
		reply(w, struct{}{})
	case "GetPublicKey":
		if key.signer == nil {
			fail("UnsupportedOperationException", "it is symmetric")
			return
		}
		der, _ := x509.MarshalPKIXPublicKey(key.signer.Public())
		reply(w, map[string][]byte{"PublicKey": der})
	case "Sign":
		if key.signer == nil || key.Usage != "SIGN_VERIFY" {
			fail("InvalidKeyUsageException", key.Usage)
			return
		}
		signature, err := key.signer.Sign(rand.Reader, in.Message, crypto.SHA256)
		if err != nil {
			fail("ValidationException", err.Error())
			return
		}
		reply(w, map[string][]byte{"Signature": signature})
	case "Encrypt":
		reply(w, map[string][]byte{"CiphertextBlob": seal(key, in.Plaintext)})
	case "Decrypt":
		plaintext, ok := open(key, in.CiphertextBlob)
		if !ok {
			fail("InvalidCiphertextException", "")
			return
		}
		reply(w, map[string][]byte{"Plaintext": plaintext})
	default:
		fail("UnknownOperationException", operation)
	}
}

func (k *Key) metadata() map[string]string {
	return map[string]string{"KeyId": k.ID, "Arn": "arn:aws:kms:eu-west-1:" + Account + ":key/" + k.ID, "KeyState": "Enabled", "KeyUsage": k.Usage, "KeySpec": k.Spec}
}

// seal hides nothing. It only shows which key somebody used.
func seal(key *Key, plaintext []byte) []byte {
	return []byte(key.ID + "\n" + base64.StdEncoding.EncodeToString(plaintext))
}

func open(key *Key, sealed []byte) ([]byte, bool) {
	id, text, ok := bytes.Cut(sealed, []byte("\n"))
	plaintext, err := base64.StdEncoding.DecodeString(string(text))
	return plaintext, ok && err == nil && string(id) == key.ID
}

func checksum(data []byte) string {
	return strconv.FormatUint(uint64(crc32.Checksum(data, crc32.MakeTable(crc32.Castagnoli))), 10)
}

type gcpInput struct {
	Purpose  string `json:"purpose"`
	Template struct {
		Algorithm       string `json:"algorithm"`
		ProtectionLevel string `json:"protectionLevel"`
	} `json:"versionTemplate"`
	Digest struct {
		SHA256 []byte `json:"sha256"`
	} `json:"digest"`
	Policy     json.RawMessage `json:"policy"`
	Plaintext  []byte          `json:"plaintext"`
	Ciphertext []byte          `json:"ciphertext"`
}

func (f *Front) gcp(w http.ResponseWriter, r *http.Request) {
	path, _ := url.PathUnescape(strings.TrimPrefix(r.URL.Path, "/v1/"))
	name, verb, _ := strings.Cut(path, ":")
	var in gcpInput
	if r.Method == http.MethodPost {
		_ = json.NewDecoder(r.Body).Decode(&in)
	}
	operation := verb
	switch {
	case verb != "":
	case r.Method == http.MethodPost && strings.HasSuffix(name, "/keyRings"):
		operation = "createKeyRing"
	case r.Method == http.MethodPost && strings.HasSuffix(name, "/cryptoKeys"):
		operation = "createCryptoKey"
	case strings.HasSuffix(name, "/publicKey"):
		operation = "getPublicKey"
	case strings.Contains(name, "/cryptoKeyVersions/"):
		operation = "getCryptoKeyVersion"
	default:
		operation = "getCryptoKey"
	}
	f.calls = append(f.calls, operation)
	fail := func(status int, code string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": status, "status": code, "message": operation + " " + name}})
	}
	if code := f.refuse[operation]; code != "" {
		fail(http.StatusForbidden, code)
		return
	}
	switch operation {
	case "createKeyRing":
		ring := name + "/" + r.URL.Query().Get("keyRingId")
		if f.rings[ring] {
			fail(http.StatusConflict, "ALREADY_EXISTS")
			return
		}
		f.rings[ring] = true
		reply(w, map[string]string{"name": ring})
		return
	case "createCryptoKey":
		key := &Key{ID: name + "/" + r.URL.Query().Get("cryptoKeyId"), Usage: in.Purpose, Spec: in.Template.Algorithm, Level: in.Template.ProtectionLevel, Policy: json.RawMessage(`{"etag":"1"}`)}
		if f.keys[key.ID] != nil {
			fail(http.StatusConflict, "ALREADY_EXISTS")
			return
		}
		if err := f.add(key); err != nil {
			fail(http.StatusBadRequest, "INVALID_ARGUMENT")
			return
		}
		reply(w, key.cryptoKey())
		return
	}
	of, version, _ := strings.Cut(name, "/cryptoKeyVersions/")
	key := f.keys[of]
	if key == nil || version != "" && strings.TrimSuffix(version, "/publicKey") != "1" {
		fail(http.StatusNotFound, "NOT_FOUND")
		return
	}
	switch operation {
	case "getCryptoKey":
		reply(w, key.cryptoKey())
	case "getCryptoKeyVersion":
		reply(w, map[string]string{"name": name, "state": "ENABLED", "algorithm": key.Spec, "protectionLevel": key.Level})
	case "getIamPolicy":
		reply(w, key.Policy)
	case "setIamPolicy":
		// As the real one, it takes no change of a policy that somebody else changed.
		var before, after map[string]any
		if json.Unmarshal(key.Policy, &before) != nil || json.Unmarshal(in.Policy, &after) != nil || before["etag"] != after["etag"] {
			fail(http.StatusConflict, "ABORTED")
			return
		}
		after["etag"] = fmt.Sprint(before["etag"], "1")
		key.Policy, _ = json.Marshal(after)
		reply(w, key.Policy)
	case "getPublicKey":
		der, _ := x509.MarshalPKIXPublicKey(key.signer.Public())
		reply(w, map[string]string{"pem": string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))})
	case "asymmetricSign":
		signature, err := key.signer.Sign(rand.Reader, in.Digest.SHA256, crypto.SHA256)
		if err != nil {
			fail(http.StatusBadRequest, "INVALID_ARGUMENT")
			return
		}
		reply(w, map[string]any{"signature": signature, "signatureCrc32c": checksum(signature), "verifiedDigestCrc32c": true})
	case "encrypt":
		reply(w, map[string][]byte{"ciphertext": seal(key, in.Plaintext)})
	case "decrypt":
		plaintext, ok := open(key, in.Ciphertext)
		if !ok {
			fail(http.StatusBadRequest, "INVALID_ARGUMENT")
			return
		}
		reply(w, map[string][]byte{"plaintext": plaintext})
	default:
		fail(http.StatusNotFound, "UNIMPLEMENTED")
	}
}

func (k *Key) cryptoKey() map[string]any {
	return map[string]any{"name": k.ID, "purpose": k.Usage, "versionTemplate": map[string]string{"algorithm": k.Spec, "protectionLevel": k.Level}}
}
