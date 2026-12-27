package awsfront

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/flanksource/telltale/pkg/vault/attest"
	"github.com/flanksource/telltale/pkg/vault/vaulttest/authority"
)

func (f *Front) keyOf(c *call) *ecdh.PrivateKey {
	var input struct{ KeyId string }
	if json.Unmarshal(c.body, &input) != nil {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.keys[lastPart(input.KeyId)]
}

func (f *Front) getPublicKey(w http.ResponseWriter, c *call, key *ecdh.PrivateKey) {
	var input struct{ KeyId string }
	_ = json.Unmarshal(c.body, &input)
	body, err := publicKeyAnswer(input.KeyId, key)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	answer(w, json.RawMessage(body))
}

func publicKeyAnswer(id string, key *ecdh.PrivateKey) ([]byte, error) {
	der, err := x509.MarshalPKIXPublicKey(key.PublicKey())
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{"KeyId": id, "PublicKey": der, "KeySpec": "ECC_NIST_P256", "KeyUsage": "KEY_AGREEMENT", "KeyAgreementAlgorithms": []string{"ECDH"}})
}

type deriveInput struct {
	KeyId                 string
	KeyAgreementAlgorithm string
	PublicKey             []byte
	Recipient             *struct {
		KeyEncryptionAlgorithm string
		AttestationDocument    []byte
	}
}

// derive is DeriveSharedSecret as KMS does it for an attested caller: it checks
// the document, then the key's policy with what the document says, and answers
// only to the document's key.
func (f *Front) derive(w http.ResponseWriter, r *http.Request, c *call) {
	var input deriveInput
	key := f.keyOf(c)
	if err := json.Unmarshal(c.body, &input); err != nil || key == nil || input.KeyAgreementAlgorithm != "ECDH" {
		f.refuse(w, c, "ValidationException", "that is not a key for agreement")
		return
	}
	var document *attest.Document
	if input.Recipient != nil {
		var err error
		if document, err = attest.Nitro(input.Recipient.AttestationDocument, f.Nitro.Pool(), attest.Recent(time.Now(), 5*time.Minute)); err != nil {
			f.refuse(w, c, "ValidationException", err.Error())
			return
		}
	}
	detail := map[string]any{"requestParameters": map[string]any{"keyId": input.KeyId, "keyAgreementAlgorithm": "ECDH"}, "resources": []map[string]string{{"ARN": input.KeyId, "type": "AWS::KMS::Key"}}}
	if document != nil {
		recipient := map[string]any{"attestationDocumentModuleId": document.ModuleID}
		for _, index := range []string{"4", "7", "8", "9", "12", "16", "23"} {
			if value := document.PCRs[index]; value != "" {
				recipient["attestationDocumentNitroTPMPCR"+index] = value
			}
		}
		detail["additionalEventData"] = map[string]any{"recipient": recipient}
	}
	if err := f.allowed(r.Context(), c, input.KeyId, document); err != nil {
		detail["errorCode"] = "AccessDenied"
		f.record(c, "kms.amazonaws.com", "DeriveSharedSecret", detail)
		f.refuse(w, c, "AccessDeniedException", err.Error())
		return
	}
	f.record(c, "kms.amazonaws.com", "DeriveSharedSecret", detail)
	remote, err := attest.ParseP256(input.PublicKey)
	if err != nil {
		f.refuse(w, c, "ValidationException", err.Error())
		return
	}
	secret, err := key.ECDH(remote)
	if err != nil {
		f.refuse(w, c, "ValidationException", err.Error())
		return
	}
	if document == nil {
		answer(w, map[string]any{"KeyId": input.KeyId, "SharedSecret": secret, "KeyAgreementAlgorithm": "ECDH"})
		return
	}
	public, err := x509.ParsePKIXPublicKey(document.PublicKey)
	recipient, isRSA := public.(*rsa.PublicKey)
	if err != nil || !isRSA || input.Recipient.KeyEncryptionAlgorithm != "RSAES_OAEP_SHA_256" {
		f.refuse(w, c, "ValidationException", "the document has no RSA key to encrypt to")
		return
	}
	sealed, err := authority.CMS(secret, recipient)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	answer(w, map[string]any{"KeyId": input.KeyId, "CiphertextForRecipient": sealed, "KeyAgreementAlgorithm": "ECDH"})
}

type oneOrMore []string

func (o *oneOrMore) UnmarshalJSON(data []byte) error {
	if bytes.HasPrefix(data, []byte("[")) {
		return json.Unmarshal(data, (*[]string)(o))
	}
	*o = []string{""}
	return json.Unmarshal(data, &(*o)[0])
}

// allowed evaluates the key's policy, as MiniStack stores it. It has only the
// condition that the vault's keys use, and refuses any other.
func (f *Front) allowed(ctx context.Context, c *call, key string, document *attest.Document) error {
	text, err := f.keyPolicy(ctx, c.session.account, key)
	if err != nil {
		return err
	}
	var policy struct {
		Statement []struct {
			Effect    string
			Principal map[string]oneOrMore
			Action    oneOrMore
			Condition map[string]map[string]string
		}
	}
	if err := json.Unmarshal([]byte(text), &policy); err != nil {
		return err
	}
	for _, statement := range policy.Statement {
		if statement.Effect != "Allow" || !matches(statement.Action, "kms:DeriveSharedSecret") || !matches(statement.Principal["AWS"], c.session.role) {
			continue
		}
		if satisfied(statement.Condition, document) {
			return nil
		}
	}
	return errors.New("the key policy does not allow kms:DeriveSharedSecret for this caller and its attestation")
}

func matches(patterns []string, value string) bool {
	for _, pattern := range patterns {
		if pattern == "*" || pattern == value || strings.HasSuffix(pattern, "*") && strings.HasPrefix(value, strings.TrimSuffix(pattern, "*")) {
			return true
		}
	}
	return false
}

func satisfied(condition map[string]map[string]string, document *attest.Document) bool {
	for operator, values := range condition {
		for name, want := range values {
			index, isPCR := strings.CutPrefix(name, "kms:RecipientAttestation:NitroTPMPCR")
			if operator != "StringEqualsIgnoreCase" || !isPCR || document == nil || document.Enclave || !strings.EqualFold(document.PCRs[index], want) {
				return false
			}
		}
	}
	return true
}

func (f *Front) keyPolicy(ctx context.Context, account, key string) (string, error) {
	body, err := json.Marshal(map[string]string{"KeyId": key, "PolicyName": "default"})
	if err != nil {
		return "", err
	}
	var output struct{ Policy string }
	return output.Policy, f.ask(ctx, account, Region, "TrentService.GetKeyPolicy", body, &output)
}

// ask calls MiniStack directly, as an account in a region.
func (f *Front) ask(ctx context.Context, account, region, target string, body []byte, into any) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, f.upstream, bytes.NewReader(body))
	if err != nil {
		return err
	}
	service := "kms"
	if strings.Contains(target, "CloudTrail") {
		service = "cloudtrail"
	}
	request.Header.Set("Content-Type", "application/x-amz-json-1.1")
	request.Header.Set("X-Amz-Target", target)
	request.Header.Set("Authorization", fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/20260101/%s/%s/aws4_request, SignedHeaders=host, Signature=0", account, region, service))
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	answer, err := io.ReadAll(response.Body)
	if err != nil {
		return err
	}
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("MiniStack %s: status %d: %s", target, response.StatusCode, answer)
	}
	return json.Unmarshal(answer, into)
}

// attest is the hypervisor's device of one machine.
func (f *Front) attest(w http.ResponseWriter, r *http.Request) {
	var claims attest.Claims
	if err := json.NewDecoder(r.Body).Decode(&claims); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	machine := f.machines[r.URL.Query().Get("machine")]
	var pcrs map[string]string
	if machine != nil {
		pcrs = machine.PCRs
	}
	f.mu.Unlock()
	if machine == nil {
		http.Error(w, "there is no such machine", http.StatusNotFound)
		return
	}
	document, err := f.Nitro.Nitro(attest.Document{ModuleID: machine.ID + "-tpm0000000000000000", At: time.Now(), PCRs: pcrs, PublicKey: claims.PublicKey, UserData: claims.UserData, Nonce: claims.Nonce})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	_, _ = w.Write(document)
}
