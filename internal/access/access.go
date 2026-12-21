// Package access checks the proof Cloudflare Access sends with every request.
package access

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Header is where Cloudflare Access puts its proof.
const Header = "Cf-Access-Jwt-Assertion"

// clockSkew is allowed because a proof is sent the moment it is made, when this machine's clock may still be behind.
const clockSkew = 30 * time.Second

// Part is a part of the site with an Access application of its own.
type Part string

const (
	Site Part = "site"
	MCP  Part = "mcp"
)

// Checker is safe for concurrent use.
type Checker struct {
	issuer    string
	audiences map[Part]string
	keys      *keys
	now       func() time.Time
}

// New takes the team's host, such as example.cloudflareaccess.com, and the audience tag of each part.
func New(team string, audiences map[Part]string) *Checker {
	issuer := "https://" + team
	return &Checker{
		issuer:    issuer,
		audiences: audiences,
		keys:      newKeys(issuer + "/cdn-cgi/access/certs"),
		now:       time.Now,
	}
}

type claims struct {
	jwt.RegisteredClaims
	Email string `json:"email"`
}

// Email gives the address, trimmed and in lower case, of whoever the proof in these headers was made for.
// Any error is a refusal. Its text holds no address, proof or key, so it may be logged.
func (c *Checker) Email(h http.Header, part Part) (string, error) {
	audience := c.audiences[part]
	if audience == "" {
		return "", fmt.Errorf("no audience tag for the part %q", part)
	}
	proof := h.Get(Header)
	if proof == "" {
		return "", errors.New("no proof")
	}

	var got claims
	_, err := jwt.ParseWithClaims(proof, &got, c.key,
		jwt.WithValidMethods([]string{jwt.SigningMethodRS256.Alg()}),
		jwt.WithIssuer(c.issuer),
		jwt.WithAudience(audience),
		jwt.WithExpirationRequired(),
		jwt.WithLeeway(clockSkew),
		jwt.WithTimeFunc(c.now),
	)
	if err != nil {
		return "", fmt.Errorf("proof refused: %w", err)
	}

	email := strings.ToLower(strings.TrimSpace(got.Email))
	if email == "" {
		return "", errors.New("proof refused: it names no email address")
	}
	return email, nil
}

func (c *Checker) key(t *jwt.Token) (any, error) {
	id, _ := t.Header["kid"].(string)
	if id == "" {
		return nil, errors.New("it names no key")
	}
	return c.keys.get(id, c.now())
}
