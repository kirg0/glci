package report

import (
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/yamlutil"
)

type ConfigLimit struct {
	Key   string
	Value int64
}

type InitConfig struct {
	URL         string
	TokenSecret string
	Limits      []ConfigLimit
	Profiles    []events.ProfileSuggested
}

func NewConfig(c InitConfig) ([]byte, error) {
	var at yamlutil.Pos
	top := []yamlutil.Entry{{Key: "version", Value: yamlutil.ValueNode(1, at)}}

	var gitlab []yamlutil.Entry
	if c.URL != "" {
		gitlab = append(gitlab, yamlutil.Entry{Key: "url", Value: yamlutil.StringNode(c.URL, at)})
	}
	if c.TokenSecret != "" {
		gitlab = append(gitlab, yamlutil.Entry{Key: "token_secret", Value: yamlutil.StringNode(c.TokenSecret, at)})
	}
	if len(c.Limits) > 0 {
		limits := make([]yamlutil.Entry, 0, len(c.Limits))
		for _, l := range c.Limits {
			limits = append(limits, yamlutil.Entry{Key: l.Key, Value: yamlutil.ValueNode(l.Value, at)})
		}
		gitlab = append(gitlab, yamlutil.Entry{Key: "limits", Value: yamlutil.MappingNode(limits, at)})
	}
	if len(gitlab) > 0 {
		top = append(top, yamlutil.Entry{Key: "gitlab", Value: yamlutil.MappingNode(gitlab, at)})
	}
	if c.TokenSecret != "" {
		secret := yamlutil.MappingNode([]yamlutil.Entry{{Key: "name", Value: yamlutil.StringNode(c.TokenSecret, at)}}, at)
		top = append(top, yamlutil.Entry{Key: "secrets", Value: yamlutil.SequenceNode([]yamlutil.Node{secret}, at)})
	}
	if len(c.Profiles) > 0 {
		top = append(top, yamlutil.Entry{Key: "profiles", Value: suggestedProfilesNode(c.Profiles)})
	}

	return yamlutil.Render(yamlutil.MappingNode(top, at))
}
