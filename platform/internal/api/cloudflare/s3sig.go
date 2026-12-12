package cloudflare

// Signature Version 4 for the S3 API, as R2 takes it: the access key ID is
// an API token's ID and the secret is the SHA-256 of the token's value
// (which is what the store keeps as the token's hash).

import (
	"bufio"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/store"
)

const (
	sigAlgorithm    = "AWS4-HMAC-SHA256"
	unsignedPayload = "UNSIGNED-PAYLOAD"
	maxClockSkew    = 15 * time.Minute
)

// s3Error is an S3 error answer.
type s3Error struct {
	Status  int
	Code    string
	Message string
}

func (e *s3Error) Error() string { return e.Code + ": " + e.Message }

var (
	errAccessDenied = &s3Error{403, "AccessDenied", "Access Denied"}
	errBadDigest    = errors.New("the body doesn't match x-amz-content-sha256")
)

func errSignature(msg string) *s3Error {
	return &s3Error{403, "SignatureDoesNotMatch", msg}
}

type sigParts struct {
	keyID, date, region, service string
	signed                       []string
	signature                    string
	amzDate                      string
	payload                      string
	presigned                    bool
	expires                      time.Duration
}

func parseSig(r *http.Request) (sigParts, *s3Error) {
	var p sigParts
	q := r.URL.Query()
	var cred string
	if h := r.Header.Get("Authorization"); h != "" {
		rest, ok := strings.CutPrefix(h, sigAlgorithm+" ")
		if !ok {
			return p, &s3Error{400, "InvalidRequest", "Only " + sigAlgorithm + " signatures are supported"}
		}
		for _, f := range strings.Split(rest, ",") {
			k, v, _ := strings.Cut(strings.TrimSpace(f), "=")
			switch k {
			case "Credential":
				cred = v
			case "SignedHeaders":
				p.signed = strings.Split(v, ";")
			case "Signature":
				p.signature = v
			}
		}
		p.amzDate = r.Header.Get("X-Amz-Date")
		if p.amzDate == "" {
			if d, err := http.ParseTime(r.Header.Get("Date")); err == nil {
				p.amzDate = d.UTC().Format("20060102T150405Z")
			}
		}
		p.payload = r.Header.Get("X-Amz-Content-Sha256")
		if p.payload == "" {
			p.payload = unsignedPayload
		}
	} else if q.Get("X-Amz-Algorithm") != "" {
		if q.Get("X-Amz-Algorithm") != sigAlgorithm {
			return p, &s3Error{400, "InvalidRequest", "Only " + sigAlgorithm + " signatures are supported"}
		}
		p.presigned = true
		cred = q.Get("X-Amz-Credential")
		p.signed = strings.Split(q.Get("X-Amz-SignedHeaders"), ";")
		p.signature = q.Get("X-Amz-Signature")
		p.amzDate = q.Get("X-Amz-Date")
		secs, err := strconv.Atoi(q.Get("X-Amz-Expires"))
		if err != nil || secs < 1 || secs > 7*24*3600 {
			return p, &s3Error{400, "AuthorizationQueryParametersError", "X-Amz-Expires must be from 1 to 604800 seconds"}
		}
		p.expires = time.Duration(secs) * time.Second
		p.payload = unsignedPayload
	} else {
		return p, errAccessDenied
	}
	parts := strings.Split(cred, "/")
	if len(parts) != 5 || parts[4] != "aws4_request" {
		return p, &s3Error{400, "AuthorizationHeaderMalformed", "The credential is malformed"}
	}
	p.keyID, p.date, p.region, p.service = parts[0], parts[1], parts[2], parts[3]
	if p.signature == "" || len(p.signed) == 0 || p.amzDate == "" {
		return p, &s3Error{400, "AuthorizationHeaderMalformed", "The signature is incomplete"}
	}
	return p, nil
}

// s3Escape is SigV4's URI encoding: everything but unreserved characters.
func s3Escape(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if 'A' <= c && c <= 'Z' || 'a' <= c && c <= 'z' || '0' <= c && c <= '9' || c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func canonicalQuery(raw string, presigned bool) string {
	type kv struct{ k, v string }
	var list []kv
	for _, part := range strings.Split(raw, "&") {
		if part == "" {
			continue
		}
		k, v, _ := strings.Cut(part, "=")
		k, _ = url.QueryUnescape(k)
		v, _ = url.QueryUnescape(v)
		if presigned && k == "X-Amz-Signature" {
			continue
		}
		list = append(list, kv{s3Escape(k), s3Escape(v)})
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].k != list[j].k {
			return list[i].k < list[j].k
		}
		return list[i].v < list[j].v
	})
	out := make([]string, len(list))
	for i, x := range list {
		out[i] = x.k + "=" + x.v
	}
	return strings.Join(out, "&")
}

func headerValue(r *http.Request, name string) string {
	switch name {
	case "host":
		return r.Host
	case "content-length":
		if r.ContentLength >= 0 && r.Header.Get("Content-Length") == "" {
			return strconv.FormatInt(r.ContentLength, 10)
		}
	case "transfer-encoding":
		return strings.Join(r.TransferEncoding, ",")
	}
	vals := r.Header.Values(name)
	for i, v := range vals {
		vals[i] = strings.Join(strings.Fields(v), " ")
	}
	return strings.Join(vals, ",")
}

func hmacSHA(key []byte, data string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(data))
	return m.Sum(nil)
}

func sha256Hex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// s3Signature computes the request's signature with secret.
func s3Signature(r *http.Request, p sigParts, secret string) string {
	path := r.URL.EscapedPath()
	if i := strings.IndexAny(r.RequestURI, "?"); r.RequestURI != "" && r.RequestURI != "*" {
		raw := r.RequestURI
		if i >= 0 {
			raw = raw[:i]
		}
		if strings.HasPrefix(raw, "/") {
			path = raw
		}
	}
	var hdrs strings.Builder
	for _, h := range p.signed {
		hdrs.WriteString(h + ":" + headerValue(r, h) + "\n")
	}
	creq := strings.Join([]string{r.Method, path, canonicalQuery(r.URL.RawQuery, p.presigned), hdrs.String(), strings.Join(p.signed, ";"), p.payload}, "\n")
	scope := p.date + "/" + p.region + "/" + p.service + "/aws4_request"
	sts := sigAlgorithm + "\n" + p.amzDate + "\n" + scope + "\n" + sha256Hex([]byte(creq))
	k := hmacSHA([]byte("AWS4"+secret), p.date)
	k = hmacSHA(k, p.region)
	k = hmacSHA(k, p.service)
	k = hmacSHA(k, "aws4_request")
	return hex.EncodeToString(hmacSHA(k, sts))
}

// s3Auth checks the request's signature and returns the token's principal.
func s3Auth(st store.State, r *http.Request, now time.Time) (auth.Principal, sigParts, *s3Error) {
	p, e := parseSig(r)
	if e != nil {
		return auth.Principal{}, p, e
	}
	t, err := time.Parse("20060102T150405Z", p.amzDate)
	if err != nil {
		return auth.Principal{}, p, &s3Error{400, "AuthorizationHeaderMalformed", "X-Amz-Date is malformed"}
	}
	if p.presigned {
		if now.Before(t.Add(-maxClockSkew)) || now.After(t.Add(p.expires)) {
			return auth.Principal{}, p, &s3Error{403, "AccessDenied", "Request has expired"}
		}
	} else if d := now.Sub(t); d > maxClockSkew || d < -maxClockSkew {
		return auth.Principal{}, p, &s3Error{403, "RequestTimeTooSkewed", "The difference between the request time and the server's time is too large"}
	}
	var tok *store.Token
	for i := range st.Tokens {
		if st.Tokens[i].ID == p.keyID {
			tok = &st.Tokens[i]
		}
	}
	if tok == nil || tok.Status != "active" || (tok.ExpiresOn != nil && now.After(*tok.ExpiresOn)) {
		return auth.Principal{}, p, &s3Error{403, "InvalidAccessKeyId", "The access key ID doesn't exist or isn't active"}
	}
	want := s3Signature(r, p, tok.Hash)
	if subtle.ConstantTimeCompare([]byte(want), []byte(p.signature)) != 1 {
		return auth.Principal{}, p, errSignature("The request signature we calculated does not match the signature you provided. Check your key and signing method.")
	}
	for _, u := range st.Users {
		if u.ID == tok.UserID {
			return auth.Principal{Token: *tok, User: u}, p, nil
		}
	}
	return auth.Principal{}, p, errAccessDenied
}

// s3Body is the request's payload: aws-chunked bodies are decoded, and a
// body whose SHA-256 was signed fails at its end if it doesn't match.
func s3Body(r *http.Request, payload string) (io.Reader, int64) {
	size := r.ContentLength
	if strings.HasPrefix(payload, "STREAMING-") {
		size = -1
		if n, err := strconv.ParseInt(r.Header.Get("X-Amz-Decoded-Content-Length"), 10, 64); err == nil {
			size = n
		}
		return &chunked{r: bufio.NewReader(r.Body)}, size
	}
	if payload != unsignedPayload && len(payload) == 64 {
		return &digestReader{r: r.Body, h: sha256.New(), want: payload}, size
	}
	return r.Body, size
}

type digestReader struct {
	r    io.Reader
	h    hash.Hash
	want string
}

func (d *digestReader) Read(p []byte) (int, error) {
	n, err := d.r.Read(p)
	d.h.Write(p[:n])
	if err == io.EOF && hex.EncodeToString(d.h.Sum(nil)) != d.want {
		return n, errBadDigest
	}
	return n, err
}

// chunked decodes aws-chunked: "<hex size>[;chunk-signature=…]\r\n<data>\r\n",
// ending with a zero-size chunk and optional trailers. Chunk signatures
// aren't checked: the seed signature covers the request, TLS the bytes.
type chunked struct {
	r    *bufio.Reader
	left int64
	done bool
}

func (c *chunked) Read(p []byte) (int, error) {
	for c.left == 0 {
		if c.done {
			return 0, io.EOF
		}
		line, err := c.r.ReadString('\n')
		if err != nil {
			return 0, io.ErrUnexpectedEOF
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" { // the CRLF after a chunk's data
			continue
		}
		sz, _, _ := strings.Cut(line, ";")
		n, err := strconv.ParseInt(strings.TrimSpace(sz), 16, 64)
		if err != nil || n < 0 {
			return 0, errors.New("malformed aws-chunked body")
		}
		if n == 0 {
			c.done = true
			// Trailers (checksums) up to an empty line, or the end.
			for {
				l, err := c.r.ReadString('\n')
				if strings.TrimSpace(l) == "" || err != nil {
					break
				}
			}
			return 0, io.EOF
		}
		c.left = n
	}
	if int64(len(p)) > c.left {
		p = p[:c.left]
	}
	n, err := c.r.Read(p)
	c.left -= int64(n)
	if err == io.EOF {
		return n, io.ErrUnexpectedEOF
	}
	return n, err
}
