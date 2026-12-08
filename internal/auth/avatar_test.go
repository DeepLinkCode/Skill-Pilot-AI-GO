package auth

import "testing"

func TestAvatarURL(t *testing.T) {
	const gravatar = "https://gravatar.com/avatar/8b47e8511a0f03d19530c8946a93b4054928d8dc7756c33fba6556d2c623c6f7?s=80&d=404"
	cases := []struct {
		name string
		id   Identity
		want string
	}{
		{"github photo wins", Identity{Picture: "https://avatars.githubusercontent.com/u/1?v=4", Email: "a@b.c", EmailVerified: true},
			"https://avatars.githubusercontent.com/u/1?v=4"},
		{"google photo", Identity{Picture: "https://lh3.googleusercontent.com/a/xyz=s96-c"}, "https://lh3.googleusercontent.com/a/xyz=s96-c"},
		{"gravatar from verified email (case-insensitive)", Identity{Email: " Alex@Deepender.Testinator.Email ", EmailVerified: true}, gravatar},
		{"auth0 default picture is skipped for gravatar",
			Identity{Picture: "https://s.gravatar.com/avatar/x?d=https%3A%2F%2Fcdn.auth0.com%2Favatars%2Far.png", Email: "alex@deepender.testinator.email", EmailVerified: true},
			gravatar},
		{"untrusted host is ignored", Identity{Picture: "https://evil.example/p.png"}, ""},
		{"http is ignored", Identity{Picture: "http://avatars.githubusercontent.com/u/1"}, ""},
		{"unverified email gets initials", Identity{Email: "a@b.c"}, ""},
		{"nothing gets initials", Identity{}, ""},
	}
	for _, c := range cases {
		if got := AvatarURL(c.id); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}
