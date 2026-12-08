package processor

import (
	"math"
	"testing"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

// constantTurnHistory is turnHistory with every lateral jerk set to value, so P95 is exactly value.
func constantTurnHistory(class string, value float64) []repository.TrackSharpTurn {
	history := turnHistory(class)
	for i := range history {
		history[i].LateralJerk = value
	}
	return history
}

// eventForTrack returns the stored event of a track, or nil.
func eventForTrack(writer *mockWriter, trackID string) *domain.EventRecord {
	for i := range writer.events {
		if writer.events[i].TrackID == trackID {
			return &writer.events[i]
		}
	}
	return nil
}

// Requirement: U2-17-03
// The threshold is exceeded only above P95. With a constant history P95 is exactly 10:
// a lateral jerk of 10 is a normal event, 10.01 is a sudden direction change.
func TestU2_17_03_AtP95IsNormalAboveP95IsAnomaly(t *testing.T) {
	writer := runDirectionChange(t, &mockReader{
		sharpTurns: []repository.TrackSharpTurn{
			sharpTurn("Car", "at-p95", 10, 45),
			sharpTurn("Car", "above-p95", 10.01, 45),
		},
		turnHistory: constantTurnHistory("Car", 10),
	})

	at, above := eventForTrack(writer, "at-p95"), eventForTrack(writer, "above-p95")
	if at == nil || at.IsAnomaly {
		t.Errorf("event at P95 = %+v; want a normal event", at)
	}
	if above == nil || !above.IsAnomaly {
		t.Errorf("event above P95 = %+v; want an anomaly", above)
	}
	if len(writer.anomalies) != 1 {
		t.Errorf("anomalies = %d; want 1", len(writer.anomalies))
	}
}

// Requirement: U2-17-01
// Only a positive lateral jerk from Team 1 is evaluated. A turn with lateral jerk 0, a
// negative value or NaN gives no event and no anomaly.
func TestU2_17_01_NonPositiveLateralJerkIsIgnored(t *testing.T) {
	writer := runDirectionChange(t, &mockReader{
		sharpTurns: []repository.TrackSharpTurn{
			sharpTurn("Car", "zero", 0, 45),
			sharpTurn("Car", "negative", -30, 45),
			sharpTurn("Car", "nan", math.NaN(), 45),
		},
		turnHistory: turnHistory("Car"),
	})

	if len(writer.events) != 0 || len(writer.anomalies) != 0 {
		t.Errorf("events = %+v, anomalies = %+v; want none", writer.events, writer.anomalies)
	}
}

// Requirement: U2-17-02
// Each class is compared with the P95 of its own history. Human turns have P95 2 and car
// turns P95 50; a lateral jerk of 10 is unusual for a human but normal for a car.
func TestU2_17_02_EachClassUsesItsOwnP95(t *testing.T) {
	writer := runDirectionChange(t, &mockReader{
		sharpTurns: []repository.TrackSharpTurn{
			sharpTurn("Human", "human-turn", 10, 45),
			sharpTurn("Car", "car-turn", 10, 45),
		},
		turnHistory: append(constantTurnHistory("Human", 2), constantTurnHistory("Car", 50)...),
	})

	human, car := eventForTrack(writer, "human-turn"), eventForTrack(writer, "car-turn")
	if human == nil || !human.IsAnomaly {
		t.Errorf("human event = %+v; want an anomaly against the human P95 of 2", human)
	}
	if car == nil || car.IsAnomaly {
		t.Errorf("car event = %+v; want a normal event against the car P95 of 50", car)
	}
}

// Requirement: U2-17-05
// The stored anomaly carries the camera, track, class, timestamp and the P95 threshold
// that was used.
func TestU2_17_05_StoresIdentityAndP95Threshold(t *testing.T) {
	turn := sharpTurn("Car", "stored-turn", 12, 45)
	writer := runDirectionChange(t, &mockReader{
		sharpTurns:  []repository.TrackSharpTurn{turn},
		turnHistory: constantTurnHistory("Car", 10),
	})

	if len(writer.events) != 1 || len(writer.anomalies) != 1 {
		t.Fatalf("events = %+v, anomalies = %+v; want one of each", writer.events, writer.anomalies)
	}
	event, anomaly := writer.events[0], writer.anomalies[0]
	if event.CameraID != "camera-1" || event.TrackID != "stored-turn" || event.ObjectType != "car" {
		t.Errorf("event identity = camera %q, track %q, class %q; want camera-1, stored-turn, car",
			event.CameraID, event.TrackID, event.ObjectType)
	}
	if !event.StartTime.Equal(turn.Time) || !anomaly.DetectedAt.Equal(turn.Time) {
		t.Errorf("times = start %v, detected %v; want %v", event.StartTime, anomaly.DetectedAt, turn.Time)
	}
	if anomaly.ThresholdValue == nil || *anomaly.ThresholdValue != 10 {
		t.Errorf("threshold = %v; want the P95 10", anomaly.ThresholdValue)
	}
	if anomaly.ObservedValue != 12 {
		t.Errorf("observed = %v; want 12", anomaly.ObservedValue)
	}
}
