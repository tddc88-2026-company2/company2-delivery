package processor

import (
	"context"
	"fmt"
	"time"
)

// viewChangeReader reads when a camera's zoom was last changed from the
// dashboard, and closes the camera's baselines. The PostgreSQL repository
// implements it; with a writer without it, baselines are learned from the
// whole training window as before.
type viewChangeReader interface {
	LatestViewChange(ctx context.Context, cameraID string) (time.Time, bool, error)
	CloseBaselines(ctx context.Context, cameraID string, at time.Time) error
}

// latestViewChange returns when the camera's zoom last changed, if ever. A
// zoom starts a new view of the camera, so its baselines are learned only from
// data after it (T1-21, U1-21-09).
// Requirement: U1-21-09
func (p *Processor) latestViewChange(ctx context.Context) (time.Time, bool, error) {
	views, ok := p.writer.(viewChangeReader)
	if !ok {
		return time.Time{}, false, nil
	}
	changed, has, err := views.LatestViewChange(ctx, p.cameraID)
	if err != nil {
		return time.Time{}, false, fmt.Errorf("read latest camera view change: %w", err)
	}
	return changed.UTC(), has, nil
}

// closeBaselinesAfterViewChange closes the camera's baselines when its zoom
// changed after they were learned and no data from the new view exists yet,
// so they are not applied to a picture they do not describe. Without a view
// change an empty recalculation goes through WriteRecalculatedBaselines,
// which closes the learned baselines but keeps the demo-stub ones; after a
// zoom those are closed too, since their sizes and speeds are in the old
// picture's coordinates as well.
// Requirement: U1-21-09
func (p *Processor) closeBaselinesAfterViewChange(ctx context.Context, recalcNow time.Time) error {
	views, ok := p.writer.(viewChangeReader)
	if !ok {
		return nil
	}
	return views.CloseBaselines(ctx, p.cameraID, recalcNow)
}
