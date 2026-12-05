package skills

import "fmt"

// Level is a proficiency on the 1–5 scale. Zero means "not held".
type Level int

const (
	None Level = iota
	Beginner
	Basic
	Intermediate
	Advanced
	Expert
)

var levelNames = [...]string{"None", "Beginner", "Basic", "Intermediate", "Advanced", "Expert"}

// Valid reports whether l is a stored proficiency (1–5).
func (l Level) Valid() bool { return l >= Beginner && l <= Expert }

func (l Level) String() string {
	if l < None || l > Expert {
		return fmt.Sprintf("Level(%d)", int(l))
	}
	return levelNames[l]
}

// Levels lists the valid proficiencies in ascending order.
func Levels() []Level { return []Level{Beginner, Basic, Intermediate, Advanced, Expert} }
