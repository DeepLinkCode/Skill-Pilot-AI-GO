package auth

import (
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"strings"
)

// AvatarHosts are the image origins avatars may load from. The web layer adds exactly these
// to the CSP img-src, so a picture from any other host is never rendered.
var AvatarHosts = []string{"https://*.googleusercontent.com", "https://avatars.githubusercontent.com",
	"https://gravatar.com", "https://*.gravatar.com"}

// AvatarURL picks the user's picture: the social provider's photo (Google, GitHub) first,
// then Gravatar for a verified email (d=404, so a missing Gravatar fails and the UI falls
// back to initials), else "" (initials only).
func AvatarURL(id Identity) string {
	if p := providerPicture(id.Picture); p != "" {
		return p
	}
	email := strings.ToLower(strings.TrimSpace(id.Email))
	if email == "" || !id.EmailVerified {
		return ""
	}
	sum := sha256.Sum256([]byte(email))
	return "https://gravatar.com/avatar/" + hex.EncodeToString(sum[:]) + "?s=80&d=404"
}

// providerPicture keeps a picture URL only if it is https on an allowed avatar host and is a
// real photo. Auth0's default for password accounts is a Gravatar URL with its own initials
// image as fallback; that is skipped so our Gravatar lookup and initials apply instead.
func providerPicture(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.User != nil || len(raw) > 2048 {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	switch {
	case strings.HasSuffix(host, ".googleusercontent.com"), host == "avatars.githubusercontent.com":
		return u.String()
	}
	return ""
}
