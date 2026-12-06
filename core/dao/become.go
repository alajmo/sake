package dao

import "strconv"

// DEFAULT_BECOME_USER is the user a command becomes when become_user isn't set
const DEFAULT_BECOME_USER = "root"

// BecomeSetting is the become and become_user of one level: the config, a
// server, a task or a command
type BecomeSetting struct {
	Become *bool
	User   string
}

// ResolveBecome returns whether to become another user, and which one, from
// the settings of the levels, innermost first (command, task, server, config).
// Each is resolved on its own, so a command can turn off the become of its
// server with `become: false`, or change only the user.
func ResolveBecome(levels ...BecomeSetting) (bool, string) {
	become := false
	for _, l := range levels {
		if l.Become != nil {
			become = *l.Become
			break
		}
	}

	user := DEFAULT_BECOME_USER
	for _, l := range levels {
		if l.User != "" {
			user = l.User
			break
		}
	}

	return become, user
}

// becomeString returns become as shown in a list or a description, "" if it
// isn't set
func becomeString(become *bool) string {
	if become == nil {
		return ""
	}
	return strconv.FormatBool(*become)
}

// firstBool returns the first of the values that is set, nil if none are
func firstBool(values ...*bool) *bool {
	for _, v := range values {
		if v != nil {
			return v
		}
	}
	return nil
}
