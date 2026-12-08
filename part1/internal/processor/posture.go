package processor

import (
	"context"
	"math"
	"time"

	"gitlab.liu.se/tddc88-2026/company2/part1/internal/domain"
)

// postureMinTopShift is how far the top edge of a human's box must move for
// a change in its aspect ratio to count as a posture change, as a fraction of
// the taller of the two boxes. A fall moves the head down and getting up
// moves it up, while a box that only gets shorter or taller at the bottom, as
// when the legs are hidden behind furniture or appear again, keeps its top
// edge. Walking people in the recorded camera data move the top edge by less.
const postureMinTopShift = 0.4

// postureEdgeMargin is the distance from an image edge within which a box is
// taken to be cut off by that edge. Only part of the person is then seen, so
// the box's aspect ratio is not the person's posture.
const postureEdgeMargin = 0.01

// updatePosture emits posture_change when a human's aspect ratio has shifted
// by more than PostureRatioThreshold within PostureWindow, and records the
// ratio for the frames after. now is the camera time of det.
func (p *Processor) updatePosture(
	ctx context.Context,
	state *domain.TrackState,
	obs domain.TrackObservation,
	det domain.Detection,
	now time.Time,
) {
	if det.ClassType != domain.ClassHuman {
		return
	}
	ratio, ok := postureRatio(det)
	if !ok {
		return
	}

	samples := samplesSince(state.PostureSamples, now.Add(-p.motion.PostureWindow))
	lower, higher := p.postureOrigins(samples, det, ratio)
	p.applyPostureChange(ctx, obs, state, det, ratio, lower, higher)

	state.PostureSamples = append(samples, domain.PostureSample{
		Time:      now,
		Ratio:     ratio,
		Detection: det,
	})
}

// samplesSince returns the samples, oldest first, from cutoff on.
func samplesSince(samples []domain.PostureSample, cutoff time.Time) []domain.PostureSample {
	for len(samples) > 0 && samples[0].Time.Before(cutoff) {
		samples = samples[1:]
	}
	return samples
}

// postureOrigins returns the oldest sample that det, with aspect ratio ratio,
// has shifted down from, and the oldest it has shifted up from, or nil for a
// direction without a shift.
func (p *Processor) postureOrigins(
	samples []domain.PostureSample,
	det domain.Detection,
	ratio float64,
) (lower, higher *domain.PostureSample) {
	for i := range samples {
		switch p.postureShift(samples[i], det, ratio) {
		case domain.PostureLower:
			if lower == nil {
				lower = &samples[i]
			}
		case domain.PostureHigher:
			if higher == nil {
				higher = &samples[i]
			}
		}
	}
	return lower, higher
}

// applyPostureChange emits posture_change for a shift that is not part of the
// change already in progress, and keeps track of which change that is.
func (p *Processor) applyPostureChange(
	ctx context.Context,
	obs domain.TrackObservation,
	state *domain.TrackState,
	det domain.Detection,
	ratio float64,
	lower, higher *domain.PostureSample,
) {
	// A change in progress ends when the window no longer holds a shift in
	// its direction, so that the next change in it gives a new event
	if (state.PostureChange == domain.PostureLower && lower == nil) ||
		(state.PostureChange == domain.PostureHigher && higher == nil) {
		state.PostureChange = domain.PostureNone
	}

	switch {
	case lower != nil && state.PostureChange != domain.PostureLower:
		p.emitPostureChange(ctx, obs, state, det, ratio, *lower)
		state.PostureChange = domain.PostureLower
	case higher != nil && state.PostureChange != domain.PostureHigher:
		p.emitPostureChange(ctx, obs, state, det, ratio, *higher)
		state.PostureChange = domain.PostureHigher
	}
}

// postureRatio returns the height divided by the width of det's bounding box,
// or false when the box gives no posture: when it is empty, not a number, or
// cut off by an image edge.
func postureRatio(det domain.Detection) (float64, bool) {
	top := float64(det.BoundingBoxTop)
	bottom := float64(det.BoundingBoxBottom)
	left := float64(det.BoundingBoxLeft)
	right := float64(det.BoundingBoxRight)
	height := bottom - top
	width := right - left
	// NaN fails every comparison, so a NaN side is caught here as well
	if !(height > 0 && width > 0) || math.IsInf(height, 0) || math.IsInf(width, 0) {
		return 0, false
	}
	if top <= postureEdgeMargin || left <= postureEdgeMargin ||
		bottom >= 1-postureEdgeMargin || right >= 1-postureEdgeMargin {
		return 0, false
	}
	return height / width, true
}

// postureShift returns the direction in which det, with aspect ratio ratio,
// has changed posture since before, or PostureNone when the ratio has
// shifted by at most PostureRatioThreshold or the top edge has not moved with
// it.
func (p *Processor) postureShift(
	before domain.PostureSample,
	det domain.Detection,
	ratio float64,
) domain.PostureChange {
	prev := before.Detection
	heightBefore := float64(prev.BoundingBoxBottom - prev.BoundingBoxTop)
	heightAfter := float64(det.BoundingBoxBottom - det.BoundingBoxTop)
	minShift := postureMinTopShift * math.Max(heightBefore, heightAfter)
	// Positive when the top edge has moved down the image
	topShift := float64(det.BoundingBoxTop - prev.BoundingBoxTop)

	delta := ratio - before.Ratio
	threshold := p.motion.PostureRatioThreshold
	switch {
	case delta < -threshold && topShift >= minShift:
		return domain.PostureLower
	case delta > threshold && -topShift >= minShift:
		return domain.PostureHigher
	}
	return domain.PostureNone
}

// emitPostureChange writes posture_change for det, measured from before.
func (p *Processor) emitPostureChange(
	ctx context.Context,
	obs domain.TrackObservation,
	state *domain.TrackState,
	det domain.Detection,
	ratio float64,
	before domain.PostureSample,
) {
	prior := before.Detection
	ratioBefore := before.Ratio
	event := newEvent(keyOf(obs, state.TrackID), "posture_change", obs.Timestamp, det)
	event.Position = &domain.Position{
		X: float64(det.BoundingBoxLeft+det.BoundingBoxRight) / 2,
		Y: float64(det.BoundingBoxTop+det.BoundingBoxBottom) / 2,
	}
	event.AspectRatio = &ratio
	event.AspectRatioBefore = &ratioBefore
	event.DetectionBefore = &prior
	p.writeEvent(ctx, event)
}
