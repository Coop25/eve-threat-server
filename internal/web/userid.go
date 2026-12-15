package web

import "strconv"

const evePrefix = "eve:"

// eveID parses an EVE character ID: 8-10 digits, no leading zero, at most
// 2147483647.
func eveID(s string) (int64, bool) {
	if len(s) < 8 || len(s) > 10 || s[0] == '0' {
		return 0, false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n > 2147483647 {
		return 0, false
	}
	return n, true
}

// normalizeUserID turns what an admin typed into a canonical user ID: a bare
// Discord snowflake, or eve:<characterID> (also accepted as a bare character
// ID). It does not trim.
func normalizeUserID(raw string) (string, bool) {
	if validSnowflake(raw) {
		return raw, true
	}
	if len(raw) > len(evePrefix) && raw[:len(evePrefix)] == evePrefix {
		raw = raw[len(evePrefix):]
	}
	if _, ok := eveID(raw); ok {
		return evePrefix + raw, true
	}
	return "", false
}

// validUserID accepts canonical forms only: a bare snowflake or eve:<n>.
func validUserID(id string) bool {
	if validSnowflake(id) {
		return true
	}
	_, ok := eveCharacterID(id)
	return ok
}

// eveCharacterID returns the character ID from an eve:<n> user ID.
func eveCharacterID(id string) (int64, bool) {
	if len(id) <= len(evePrefix) || id[:len(evePrefix)] != evePrefix {
		return 0, false
	}
	return eveID(id[len(evePrefix):])
}

// userProvider is "eve" for eve:<n> IDs and "discord" otherwise.
func userProvider(id string) string {
	if len(id) >= len(evePrefix) && id[:len(evePrefix)] == evePrefix {
		return "eve"
	}
	return "discord"
}
