package instance

// WorldFit is whether a game build opens a saved world.
type WorldFit int

const (
	// WorldFitUnknown is a world or a build whose version is not known.
	WorldFitUnknown WorldFit = iota
	// WorldFits is a world the build opens.
	WorldFits
	// WorldTooNew is a world a newer game saved. The build does not refuse it: it starts a new, empty
	// world in its place.
	WorldTooNew
)

// FitWorld compares the version a world was saved with and the highest one a build reads, each 0 when
// it is not known.
func FitWorld(world, reads int) WorldFit {
	switch {
	case world <= 0 || reads <= 0:
		return WorldFitUnknown
	case world > reads:
		return WorldTooNew
	}
	return WorldFits
}

// Known renders f for the API: whether the world fits, nil when that is not known.
func (f WorldFit) Known() *bool {
	if f == WorldFitUnknown {
		return nil
	}
	fits := f == WorldFits
	return &fits
}
