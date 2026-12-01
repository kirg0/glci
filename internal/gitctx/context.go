package gitctx

import "slices"

type ShallowSign uint8

const (
	ShallowDepth ShallowSign = iota + 1
	ShallowBare
	ShallowNoDefaultBranch
)

func (s ShallowSign) String() string {
	switch s {
	case ShallowDepth:
		return "shallow-repository"
	case ShallowBare:
		return "bare-repository"
	case ShallowNoDefaultBranch:
		return "no-default-branch"
	default:
		return "invalid"
	}
}

type Shallow struct {
	Incomplete Flag
	Signs      []ShallowSign
	Reason     string
}

func (s Shallow) Has(sign ShallowSign) bool {
	return slices.Contains(s.Signs, sign)
}

type Context struct {
	Root   string
	Asked  bool
	Repo   Flag
	Reason string

	HeadSHA   Value
	ShortSHA  Value
	BeforeSHA Value
	Branch    Value
	Tag       Value
	RemoteURL Value

	// DefaultBranch is only where refs/remotes/origin/HEAD points; DefaultName is
	// the name Reader.DefaultBranch settles on, the one compared against the clone.
	DefaultBranch Value
	DefaultName   Value

	Message     Value
	Title       Value
	Description Value
	Timestamp   Value
	Author      Value

	Detached Flag
	Shallow  Shallow
}

func blank(root, reason string) Context {
	v := Unknown(reason)
	return Context{
		Root:          root,
		Reason:        reason,
		HeadSHA:       v,
		ShortSHA:      v,
		BeforeSHA:     v,
		Branch:        v,
		Tag:           v,
		RemoteURL:     v,
		DefaultBranch: v,
		DefaultName:   v,
		Message:       v,
		Title:         v,
		Description:   v,
		Timestamp:     v,
		Author:        v,
		Detached:      FlagUnknown,
		Shallow:       Shallow{Incomplete: FlagUnknown},
	}
}
