package caddy

// Request logs, and leaving the visitor's IP out of them for some hostnames.
//
// Caddy names a request's log after its hostname ("http.log.access.<name>"),
// and each log below picks its lines by that name. With IP logging on
// everywhere (the default), every request goes to the "access" log as it is.
//
// Once any hostname has it off, lines without the visitor become the default
// and the other hostnames opt back in by name. So a request boxx can't place
// (an unknown Host, or odd capitals in a known one) is logged without its IP.

// noIPLogger is the log name of requests whose visitor isn't recorded.
const noIPLogger = "noip"

// serverLogs maps hostnames to log names for the HTTP server.
func serverLogs(ipHosts []string, anyNoIP bool) map[string]any {
	if !anyNoIP {
		return map[string]any{"default_logger_name": "access"}
	}
	names := map[string]any{}
	for _, h := range ipHosts {
		names[h] = "access"
	}
	return map[string]any{"default_logger_name": noIPLogger, "logger_names": names}
}

// logSinks is where each log is written, and what it leaves out. Both access
// logs share one file: boxx's visit counts read it, and need only the host.
func logSinks(anyNoIP bool) map[string]any {
	file := map[string]any{"output": "file", "filename": "/data/logs/access.log"}
	access := map[string]any{
		"writer":  file,
		"encoder": map[string]any{"format": "json"},
		"include": []string{"http.log.access"},
		"level":   "INFO",
	}
	if !anyNoIP {
		return map[string]any{"access": access}
	}

	accessNoIP := "http.log.access." + noIPLogger
	errorNoIP := "http.log.error." + noIPLogger
	access["exclude"] = []string{accessNoIP}
	return map[string]any{
		"access": access,
		"access_noip": map[string]any{
			"writer":  file,
			"encoder": noIPEncoder(),
			"include": []string{accessNoIP},
			"level":   "INFO",
		},
		// Caddy's own log (docker logs boxx-proxy) repeats requests too. The
		// proxy handler's messages don't say which hostname they're about, so
		// they lose the visitor for every hostname.
		"default": map[string]any{"exclude": []string{accessNoIP, errorNoIP, "http.handlers"}},
		"errors_noip": map[string]any{
			"writer":  map[string]any{"output": "stderr"},
			"encoder": noIPEncoder(),
			"include": []string{errorNoIP, "http.handlers"},
		},
	}
}

// noIPEncoder writes JSON lines without the IP address, or what else could
// point to a person: the headers (X-Forwarded-For, User-Agent, Referer) and
// whatever follows the "?" in the address.
func noIPEncoder() map[string]any {
	drop := map[string]any{"filter": "delete"}
	return map[string]any{
		"format": "filter",
		"wrap":   map[string]any{"format": "json"},
		"fields": map[string]any{
			"request>remote_ip":   drop,
			"request>remote_port": drop,
			"request>client_ip":   drop,
			"request>headers":     drop,
			"request>uri":         map[string]any{"filter": "regexp", "regexp": "\\?.*$", "value": ""},
			"resp_headers":        drop,
			"user_id":             drop,
		},
	}
}
