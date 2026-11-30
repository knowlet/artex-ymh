package server

import "strings"

// archiveWinLongPath is the length at which a classic Windows path stops
// fitting in MAX_PATH. The kernel accepts a path only while it is shorter
// than 248 bytes (MAX_PATH 260, minus room for an 8.3 name).
const archiveWinLongPath = 248

// extendedLengthPath returns path, or its absolute extended-length form when
// path is a long local or UNC path. Paths that already use \\?\, \??\, or a
// device prefix are returned unchanged. Short paths are returned unchanged.
func extendedLengthPath(path string) string {
	if windowsPathIsPrefixed(path) {
		return path
	}
	slash := strings.ReplaceAll(path, "/", `\`)
	if !windowsPathIsAbsolute(slash) {
		return path
	}
	cleaned := cleanWinPath(slash)
	if len(slash) < archiveWinLongPath && len(cleaned) < archiveWinLongPath {
		return path
	}
	if strings.HasPrefix(cleaned, `\\`) {
		return `\\?\UNC\` + strings.TrimPrefix(cleaned, `\\`)
	}
	return `\\?\` + cleaned
}

func windowsPathIsPrefixed(path string) bool {
	if len(path) < 4 {
		return false
	}
	if path[0] == '\\' && path[1] == '?' && path[2] == '?' && (path[3] == '\\' || path[3] == '/') {
		return true
	}
	sep0 := path[0] == '\\' || path[0] == '/'
	sep1 := path[1] == '\\' || path[1] == '/'
	sep3 := path[3] == '\\' || path[3] == '/'
	return sep0 && sep1 && sep3 && (path[2] == '?' || path[2] == '.')
}

func windowsPathIsAbsolute(slash string) bool {
	if strings.HasPrefix(slash, `\\`) {
		return true
	}
	return len(slash) >= 3 && slash[1] == ':' && slash[2] == '\\'
}

func cleanWinPath(path string) string {
	if strings.HasPrefix(path, `\\`) {
		rest := strings.TrimPrefix(path, `\\`)
		parts := strings.Split(rest, `\`)
		if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
			return path
		}
		prefix := `\\` + parts[0] + `\` + parts[1]
		tail := cleanWinSegments(parts[2:])
		if tail == "" {
			return prefix
		}
		return prefix + `\` + tail
	}
	if len(path) >= 2 && path[1] == ':' {
		rest := ""
		if len(path) > 2 {
			rest = strings.TrimPrefix(path[2:], `\`)
		}
		tail := cleanWinSegments(strings.Split(rest, `\`))
		if tail == "" {
			return path[:2] + `\`
		}
		return path[:2] + `\` + tail
	}
	return path
}

func cleanWinSegments(parts []string) string {
	stack := make([]string, 0, len(parts))
	for _, part := range parts {
		switch part {
		case "", ".":
			continue
		case "..":
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		default:
			stack = append(stack, part)
		}
	}
	return strings.Join(stack, `\`)
}
