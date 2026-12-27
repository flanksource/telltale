package awsfront

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/golang-jwt/jwt/v5"
)

// S3 is a client that acts as an account.
func (f *Front) S3(account string) *s3.Client {
	return s3.New(s3.Options{Region: Region, BaseEndpoint: &f.URL, UsePathStyle: true, RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired, Credentials: credentials.NewStaticCredentialsProvider(account, "test", "")})
}

// Config is an SDK configuration that acts as an account.
func (f *Front) Config(account string) aws.Config {
	return aws.Config{Region: Region, BaseEndpoint: &f.URL, Credentials: credentials.NewStaticCredentialsProvider(account, "test", "")}
}

// WebRoot is the certificate of the issuer's server in PEM.
func (f *Front) WebRoot() []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: f.web.Certificate().Raw})
}

func (f *Front) serveKeys(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/.well-known/openid-configuration":
		answer(w, map[string]string{"issuer": f.Issuer, "jwks_uri": f.Issuer + "/.well-known/jwks.json"})
	case "/.well-known/jwks.json":
		point, err := f.tokens.PublicKey.Bytes()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		encode := base64.RawURLEncoding.EncodeToString
		answer(w, map[string]any{"keys": []map[string]string{{"kty": "EC", "kid": "front", "use": "sig", "alg": "ES384", "crv": "P-384", "x": encode(point[1:49]), "y": encode(point[49:])}}})
	default:
		http.NotFound(w, r)
	}
}

// identityToken is GetWebIdentityToken with the claims that AWS documents.
func (f *Front) identityToken(w http.ResponseWriter, c *call) {
	f.mu.Lock()
	federated := f.federated[c.session.account]
	f.mu.Unlock()
	if !federated {
		f.refuse(w, c, "OutboundWebIdentityFederationDisabledException", "outbound federation is off")
		return
	}
	now := time.Now()
	about := map[string]any{"aws_account": c.session.account, "source_region": Region, "principal_id": c.session.role}
	if m := c.session.machine; m != nil {
		about["ec2_source_instance_arn"] = fmt.Sprintf("arn:aws:ec2:%s:%s:instance/%s", Region, m.Account, m.ID)
		about["ec2_role_delivery"] = "2.0"
	}
	tags := map[string]string{}
	for i := 1; c.form.Has(fmt.Sprintf("Tags.member.%d.Key", i)); i++ {
		tags[c.form.Get(fmt.Sprintf("Tags.member.%d.Key", i))] = c.form.Get(fmt.Sprintf("Tags.member.%d.Value", i))
	}
	about["request_tags"] = tags
	token := jwt.NewWithClaims(jwt.SigningMethodES384, jwt.MapClaims{
		"iss": f.Issuer, "aud": c.form.Get("Audience.member.1"), "sub": c.session.role, "iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(), "jti": rand.Text(), "https://sts.amazonaws.com/": about,
	})
	token.Header["kid"] = "front"
	signed, err := token.SignedString(f.tokens)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/xml")
	_, _ = fmt.Fprintf(w, `<GetWebIdentityTokenResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><GetWebIdentityTokenResult><WebIdentityToken>%s</WebIdentityToken><Expiration>%s</Expiration></GetWebIdentityTokenResult></GetWebIdentityTokenResponse>`,
		signed, strings.Replace(now.Add(5*time.Minute).UTC().Format(time.RFC3339), "+00:00", "Z", 1))
}
