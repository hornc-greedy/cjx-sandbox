package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
)

// A Login is one machine entry of the netrc file. It holds the HTTP Basic login
// the firewall sends to Host, or with "*.d" to d and every host below it.
type Login struct {
	Host     string
	User     string
	Password string
}

// NetrcPath is the file the logins live in, in the format of ~/.netrc.
func NetrcPath() string { return Path("netrc") }

// Logins reads the netrc file. No file means no logins. shared reports whether
// users other than the owner may read it.
func Logins() (logins []Login, shared bool, err error) {
	path := NetrcPath()
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false, err
	}
	logins, err = parseNetrc(string(data))
	if err != nil {
		return nil, false, fmt.Errorf("%s: %w", path, err)
	}
	return logins, info.Mode().Perm()&0o077 != 0, nil
}

// parseNetrc reads machine, login and password tokens. A default entry would
// send a login to every host, so it is refused like any other keyword. Errors
// name a stray word by its position, since a password with a space in it
// shifts its second half into a keyword's place.
func parseNetrc(text string) ([]Login, error) {
	var logins []Login
	tokens := strings.Fields(text)
	for i := 0; i < len(tokens); i += 2 {
		if i+1 == len(tokens) {
			return nil, fmt.Errorf("word %d has no value", i+1)
		}
		value := tokens[i+1]
		switch tokens[i] {
		case "machine":
			// "*.de" would send the login to every host under a whole suffix.
			labels := strings.Split(strings.TrimPrefix(value, "*."), ".")
			if !hostRE.MatchString(value) || len(labels) < 2 {
				return nil, fmt.Errorf("machine %q is not a host or *.domain", value)
			}
			// A request to a host two entries cover would carry two logins.
			for _, l := range logins {
				if covers(l.Host, value) || covers(value, l.Host) {
					return nil, fmt.Errorf("machine %q overlaps with %q", value, l.Host)
				}
			}
			logins = append(logins, Login{Host: value})
		case "login", "password":
			if len(logins) == 0 {
				return nil, fmt.Errorf("%q comes before any machine", tokens[i])
			}
			if tokens[i] == "login" {
				logins[len(logins)-1].User = value
			} else {
				logins[len(logins)-1].Password = value
			}
		default:
			return nil, fmt.Errorf("word %d is not machine, login or password", i+1)
		}
	}
	for _, l := range logins {
		if l.User == "" || l.Password == "" {
			return nil, fmt.Errorf("machine %q needs a login and a password", l.Host)
		}
	}
	return logins, nil
}
