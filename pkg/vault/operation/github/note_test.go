package github

import (
	"testing"
	"time"

	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/vault/policy"
)

// Holders make their notes apart from each other, and the vault later finds one that
// all of them signed.
func TestNotes(t *testing.T) {
	g := NewWithT(t)
	app := policy.GitHub{AppID: "1"}
	start := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	for first := time.Duration(0); first < time.Hour; first += 47 * time.Second {
		signed := map[[32]byte]bool{}
		notes, err := Notes(app, start.Add(first), end)
		g.Expect(err).NotTo(HaveOccurred())
		for _, note := range notes {
			signed[note.Digest()] = true
		}
		for now := start.Add(first); now.Before(end); now = now.Add(31 * time.Second) {
			usable, err := Usable(app, now)
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(usable).NotTo(BeEmpty())
			g.Expect(signed).To(HaveKey(usable[0].Digest()))
			for _, note := range usable {
				g.Expect(now.Sub(note.From)).To(BeNumerically(">=", margin))
				// GitHub takes none that ends more than 10 minutes from now.
				g.Expect(note.From.Add(lasts).Sub(now)).To(And(BeNumerically(">", margin), BeNumerically("<=", 10*time.Minute)))
			}
		}
	}
	_, err := Notes(app, end.Add(lasts), end)
	g.Expect(err).To(HaveOccurred())
}
