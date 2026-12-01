package transfer

import (
	"encoding/json"
	"io"
	"time"
)

type ArtifactMeta struct {
	ExpireIn  string     `json:"expire_in"`
	CreatedAt time.Time  `json:"created_at"`
	ExpireAt  *time.Time `json:"expire_at,omitempty"`
}

func NewArtifactMeta(expireIn string, created time.Time, ttl time.Duration, never bool) ArtifactMeta {
	m := ArtifactMeta{ExpireIn: expireIn, CreatedAt: created.UTC().Truncate(time.Second)}
	if !never {
		at := m.CreatedAt.Add(ttl).Truncate(time.Second)
		m.ExpireAt = &at
	}

	return m
}

func WriteArtifactMeta(w io.Writer, m ArtifactMeta) error {
	return json.NewEncoder(w).Encode(m)
}

func ReadArtifactMeta(r io.Reader) (ArtifactMeta, error) {
	var m ArtifactMeta
	err := json.NewDecoder(r).Decode(&m)

	return m, err
}

func WriteDotenvReport(w io.Writer, vars []DotenvVar) error {
	return json.NewEncoder(w).Encode(vars)
}

func ReadDotenvReport(r io.Reader) ([]DotenvVar, error) {
	var vars []DotenvVar
	err := json.NewDecoder(r).Decode(&vars)

	return vars, err
}

func WriteJUnitReport(w io.Writer, rep JUnitReport) error {
	return json.NewEncoder(w).Encode(rep)
}

func ReadJUnitReport(r io.Reader) (JUnitReport, error) {
	var rep JUnitReport
	err := json.NewDecoder(r).Decode(&rep)

	return rep, err
}
