package skillimport_test

import (
	"testing"

	"skillpilot/internal/bootstrap"
	"skillpilot/internal/skillimport"
	"skillpilot/internal/skills"
)

func matcher(t *testing.T) *skillimport.Matcher {
	t.Helper()
	g, err := bootstrap.Graph()
	if err != nil {
		t.Fatal(err)
	}
	return skillimport.NewMatcher(g)
}

func byName(r skillimport.Result) map[string]skillimport.Match {
	out := map[string]skillimport.Match{}
	for _, m := range r.Matches {
		out[m.Name] = m
	}
	return out
}

func TestDetectProse(t *testing.T) {
	cv := `Senior engineer. 6 years building Go services with PostgreSQL and Docker.
Previously 2 yrs of React and TypeScript; I want to go deeper into Kubernetes (k8s).
Comfortable with Go testing and goroutines. Wrote a node script once.`
	got := byName(matcher(t).Detect(cv))
	want := map[string]skills.Level{
		"Golang": skills.Advanced, "PostgreSQL": skills.Advanced, "Docker": skills.Advanced,
		"React.js": skills.Basic, "TypeScript": skills.Basic, "Kubernetes": skills.Basic,
		"Go Testing": skills.Basic, "Go Concurrency": skills.Basic, "Node.js": skills.Basic,
	}
	for name, lvl := range want {
		m, ok := got[name]
		if !ok {
			t.Errorf("missing %s (got %v)", name, got)
			continue
		}
		if m.Level != lvl {
			t.Errorf("%s: level %s, want %s (evidence %q)", name, m.Level, lvl, m.Evidence)
		}
	}
	if got["Golang"].Years != 6 || !got["Golang"].FromYears {
		t.Errorf("years evidence not attached: %+v", got["Golang"])
	}
	if len(got) != len(want) {
		t.Errorf("unexpected extra matches: %v", got)
	}
}

func TestDetectIgnoresLowercaseGoVerbAndSubstrings(t *testing.T) {
	got := byName(matcher(t).Detect("Let's go to the meeting; I love javascripting and reactive ideas."))
	if len(got) != 0 {
		t.Fatalf("no skills expected, got %v", got)
	}
}

func TestDetectGoMod(t *testing.T) {
	gomod := "module example.com/app\n\ngo 1.25\n\nrequire (\n\tgithub.com/jackc/pgx/v5 v5.7.0\n\tgithub.com/go-chi/chi/v5 v5.2.0\n\tgithub.com/stretchr/testify v1.9.0 // indirect\n)\n"
	r := matcher(t).Detect(gomod)
	got := byName(r)
	if r.Kind != skillimport.KindGoMod {
		t.Fatalf("kind %s", r.Kind)
	}
	for _, n := range []string{"Golang", "PostgreSQL", "Go Web Services", "Go Testing"} {
		if _, ok := got[n]; !ok {
			t.Errorf("missing %s: %v", n, got)
		}
	}
}

func TestDetectPackageJSON(t *testing.T) {
	r := matcher(t).Detect(`{"name":"web","dependencies":{"react":"^18","next":"14"},"devDependencies":{"jest":"29","left-pad":"1"}}`)
	got := byName(r)
	if r.Kind != skillimport.KindPackageJSON || len(got) != 5 {
		t.Fatalf("kind %s, matches %v", r.Kind, got)
	}
}

func TestLevelForYears(t *testing.T) {
	for y, want := range map[float64]skills.Level{0.5: skills.Beginner, 2: skills.Basic, 4: skills.Intermediate, 7: skills.Advanced, 12: skills.Expert} {
		if got := skillimport.LevelForYears(y); got != want {
			t.Errorf("%v years: %s, want %s", y, got, want)
		}
	}
}
