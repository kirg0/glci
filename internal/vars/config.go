package vars

import "github.com/kirg0/glci/internal/errs"

func ConfigPredefined(f Facts) (Result, errs.List) {
	f.Job = nil
	return Synthesize(f, MomentRules)
}

func configTime(l Level) bool {
	switch l {
	case LevelDotenv, LevelRule, LevelJob, LevelGlobal:
		return false
	default:
		return true
	}
}

func (s *Store) Config() Collection {
	var c Store
	for _, l := range Levels() {
		if configTime(l) {
			*c.at(l) = *s.at(l)
		}
	}
	c.MaskOnly(s.maskOnly...)
	return c.Raw()
}
