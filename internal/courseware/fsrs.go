package courseware

import (
	"errors"
	"math"
	"time"
)

// FSRS-4.5 scheduling: the smallest useful slice of the Free Spaced Repetition
// Scheduler. Weights are the published defaults (open-spaced-repetition
// fsrs4anki, FSRS-4.5, 17 parameters), so a card's next due date is derived
// from memory stability, difficulty and the rating the learner gave.

// DefaultFSRSWeights are the FSRS-4.5 defaults (w0…w16).
var DefaultFSRSWeights = [17]float64{
	0.4872, 1.4003, 3.7145, 13.8206, 5.1618, 1.2298, 0.8975, 0.031, 1.6474,
	0.1367, 1.0461, 2.1072, 0.0793, 0.3246, 1.587, 0.2272, 2.8755,
}

const (
	fsrsFactor = 19.0 / 81.0
	fsrsDecay  = -0.5
	fsrsTarget = 0.9
	// fsrsMaxInterval caps a single wait at ten years; anything longer means
	// the card is effectively mastered.
	fsrsMaxInterval = 3650 * 24 * time.Hour
)

// ReviewRating is the learner's self-assessment after seeing an answer:
// 1 again (forgot), 2 hard, 3 good, 4 easy.
type ReviewRating int

const (
	RatingAgain ReviewRating = 1
	RatingHard  ReviewRating = 2
	RatingGood  ReviewRating = 3
	RatingEasy  ReviewRating = 4
)

var ErrInvalidRating = errors.New("review rating must be 1–4")

// MemoryState is what FSRS remembers about one review item between reviews.
type MemoryState struct {
	Stability      float64    `json:"stability"`
	Difficulty     float64    `json:"difficulty"`
	DueAt          time.Time  `json:"due_at"`
	LastReviewedAt *time.Time `json:"last_reviewed_at,omitempty"`
	Reps           int        `json:"reps"`
	Lapses         int        `json:"lapses"`
}

// FSRS carries one weight vector; the zero value is not usable, use NewFSRS.
type FSRS struct {
	w [17]float64
}

func NewFSRS() FSRS { return FSRS{w: DefaultFSRSWeights} }

// NewFSRSWithWeights lets a deployment (or a test) supply tuned parameters.
func NewFSRSWithWeights(weights [17]float64) FSRS { return FSRS{w: weights} }

func clampDifficulty(d float64) float64 {
	if d < 1 {
		return 1
	}
	if d > 10 {
		return 10
	}
	return d
}

func (f FSRS) initStability(rating ReviewRating) float64 {
	s := f.w[int(rating)-1]
	if s < 0.1 {
		s = 0.1
	}
	return s
}

func (f FSRS) initDifficulty(rating ReviewRating) float64 {
	return clampDifficulty(f.w[4] - math.Exp(f.w[5]*float64(int(rating)-1)) + 1)
}

// Retrievability is the probability of recalling the item after the given
// number of days since its last review, under stability s.
func (f FSRS) Retrievability(elapsedDays, stability float64) float64 {
	if stability <= 0 {
		return 0
	}
	if elapsedDays < 0 {
		elapsedDays = 0
	}
	return math.Pow(1+fsrsFactor*elapsedDays/stability, fsrsDecay)
}

// Interval returns the wait that brings retrievability back down to 90%.
func (f FSRS) Interval(stability float64) time.Duration {
	if stability <= 0 {
		return 24 * time.Hour
	}
	days := stability / fsrsFactor * (math.Pow(fsrsTarget, 1/fsrsDecay) - 1)
	if days < 1 {
		days = 1
	}
	interval := time.Duration(math.Round(days*24)) * time.Hour
	if interval > fsrsMaxInterval {
		return fsrsMaxInterval
	}
	return interval
}

func (f FSRS) nextDifficulty(d float64, rating ReviewRating) float64 {
	delta := d - f.w[6]*float64(int(rating)-3)
	return clampDifficulty(f.w[7]*f.initDifficulty(RatingEasy) + (1-f.w[7])*delta)
}

func (f FSRS) nextRecallStability(d, s, r float64, rating ReviewRating) float64 {
	hardPenalty, easyBonus := 1.0, 1.0
	if rating == RatingHard {
		hardPenalty = f.w[15]
	}
	if rating == RatingEasy {
		easyBonus = f.w[16]
	}
	next := s * (1 + math.Exp(f.w[8])*(11-d)*math.Pow(s, -f.w[9])*(math.Exp(f.w[10]*(1-r))-1)*hardPenalty*easyBonus)
	if next < 0.1 {
		next = 0.1
	}
	return next
}

func (f FSRS) nextForgetStability(d, s, r float64) float64 {
	next := f.w[11] * math.Pow(d, -f.w[12]) * (math.Pow(s+1, f.w[13]) - 1) * math.Exp(f.w[14]*(1-r))
	if next < 0.1 {
		next = 0.1
	}
	return next
}

// Preview returns the interval each rating would earn from the current state.
func (f FSRS) Preview(state MemoryState, now time.Time) map[ReviewRating]time.Duration {
	out := make(map[ReviewRating]time.Duration, 4)
	for rating := RatingAgain; rating <= RatingEasy; rating++ {
		next, _, err := f.Schedule(state, rating, now)
		if err == nil {
			out[rating] = next.DueAt.Sub(now.UTC())
		}
	}
	return out
}

// Schedule applies one rating and returns the new state with its next due
// date. A zero Stability means "never reviewed" and is initialised from the
// rating's FSRS defaults.
func (f FSRS) Schedule(state MemoryState, rating ReviewRating, now time.Time) (MemoryState, time.Duration, error) {
	if rating < RatingAgain || rating > RatingEasy {
		return state, 0, ErrInvalidRating
	}
	now = now.UTC()
	next := state
	elapsedDays := 0.0
	first := state.Stability <= 0 || state.Difficulty <= 0
	if !first && state.LastReviewedAt != nil {
		elapsedDays = now.Sub(*state.LastReviewedAt).Hours() / 24
		if elapsedDays < 0 {
			elapsedDays = 0
		}
	}
	r := f.Retrievability(elapsedDays, state.Stability)
	if first {
		next.Stability = f.initStability(rating)
		next.Difficulty = f.initDifficulty(rating)
		next.Reps = 1
		if rating == RatingAgain {
			next.Lapses = 1
		}
	} else {
		if rating == RatingAgain {
			next.Lapses = state.Lapses + 1
			next.Stability = f.nextForgetStability(state.Difficulty, state.Stability, r)
		} else {
			next.Stability = f.nextRecallStability(state.Difficulty, state.Stability, r, rating)
		}
		next.Difficulty = f.nextDifficulty(state.Difficulty, rating)
		next.Reps = state.Reps + 1
	}
	if next.Stability < 0.1 {
		next.Stability = 0.1
	}
	interval := f.Interval(next.Stability)
	next.DueAt = now.Add(interval)
	last := now
	next.LastReviewedAt = &last
	return next, interval, nil
}

// Mastery turns stability into a 0–1 "how well is this known" number for the
// dashboard: a card stable for three weeks is ~0.63, two months ~0.94.
func Mastery(state MemoryState) float64 {
	if state.Stability <= 0 {
		return 0
	}
	return 1 - math.Exp(-state.Stability/21)
}
