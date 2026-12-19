package dtselector

import "strings"

// bestEffort is the reading of a selector that doesn't parse: every token
// that could be a metric key, each assumed to read all its dimensions.
func bestEffort(s string) Result {
	keys := scanKeys(s)
	if len(keys) == 0 {
		return Result{}
	}
	out := Result{Metrics: make([]Metric, 0, len(keys))}
	for _, k := range keys {
		out.Metrics = append(out.Metrics, Metric{Key: k, AllDims: true})
	}
	return out
}

// scanKeys finds what looks like a metric key in text without parsing
// it. It prefers too many keys to too few: a key it reports that doesn't
// exist costs nothing, a key it misses could be called unread.
//
// It skips quoted strings, numbers, known transformation names after a
// colon and the arguments of a known transformation. A string that never
// closes and arguments that never close are scanned as plain text. One
// pass, no recursion.
func scanKeys(s string) []string {
	sc := scanner{s: s}
	found := set{}
	emit := func(k string, quoted bool) {
		if quoted {
			// A quoted section can hold anything: keep it as written.
			if k != "" {
				found.add(k)
			}
			return
		}
		k = strings.Trim(k, ".-:")
		if k != "" && isLetter(k[0]) {
			found.add(k)
		}
		if !strings.Contains(k, "-") {
			return
		}
		// a-b may be a subtraction written without spaces, 100-a too.
		// Each part could be a key, and so could what follows leading
		// numbers (the a-b of 100-2-a-b).
		parts := strings.Split(k, "-")
		rest, numbers := k, true
		for _, part := range parts {
			if numbers && part != "" && isDigit(part[0]) {
				rest = rest[len(part):]
				rest = strings.TrimPrefix(rest, "-")
			} else if numbers {
				numbers = false
				if rest = strings.Trim(rest, ".-:"); rest != "" && isLetter(rest[0]) {
					found.add(rest)
				}
			}
			if part = strings.Trim(part, ".:"); part != "" && isLetter(part[0]) {
				found.add(part)
			}
		}
	}
	// last is the previous word and lastEnd the offset just past it, to
	// join prefix:key when the prefix isn't a known one.
	last, lastEnd := "", -1
	for i := 0; i < len(s); {
		c := s[i]
		if c == '"' {
			if _, ok := sc.stringEnd(i); !ok {
				// Never closes: step over the quote, scan the rest.
				i++
				continue
			}
		} else if !isWord(c) {
			i++
			continue
		}
		start := i
		words, quoted, end := sc.word(i)
		i = end
		afterColon := false
		for j := start - 1; j >= 0; j-- {
			if s[j] == ' ' || s[j] == '\t' || s[j] == '\n' || s[j] == '\r' {
				continue
			}
			afterColon = s[j] == ':'
			break
		}
		if len(words) == 1 && !quoted && afterColon && transformations[words[0]] {
			if i < len(s) && s[i] == '(' {
				if end, ok := sc.closeParen(i); ok {
					i = end
				}
			}
			continue
		}
		// A known prefix and a colon carry on into the key: builtin:a.b.
		// The prefix may sit behind a hyphen, as in a.b-builtin:c.d.
		prefixed := false
		for len(words) == 1 && !quoted {
			w := words[0]
			tail := w[strings.LastIndexByte(w, '-')+1:]
			if !keyPrefixes[tail] || i+1 >= len(s) || s[i] != ':' || !(isWord(s[i+1]) || s[i+1] == '"') {
				break
			}
			if tail != w {
				emit(w, false)
			}
			words, quoted, i = sc.word(i + 1)
			for k := range words {
				words[k] = tail + ":" + words[k]
			}
			prefixed = true
		}
		for _, w := range words {
			emit(w, quoted)
			if !prefixed && afterColon && lastEnd == start-1 && last != "" {
				emit(last+":"+w, quoted)
			}
		}
		last, lastEnd = "", -1
		if len(words) == 1 && !prefixed && !quoted {
			last, lastEnd = words[0], i
		}
	}
	return found.sorted()
}

// scanner holds the text and what the scan has learned about it, so a
// hostile input can't make it look ahead to the end over and over.
type scanner struct {
	s string
	// openString, openParen: a string or a parenthesis was found that
	// never closes. From then on quotes and parentheses are plain text.
	openString, openParen bool
}

func (sc *scanner) stringEnd(i int) (int, bool) {
	if sc.openString {
		return 0, false
	}
	end, ok := stringEnd(sc.s, i)
	sc.openString = !ok
	return end, ok
}

// closeParen returns the offset just past the parenthesis closing the one
// at s[open], skipping strings, and false when it never closes.
func (sc *scanner) closeParen(open int) (int, bool) {
	if sc.openParen {
		return 0, false
	}
	depth := 0
	for i := open; i < len(sc.s); i++ {
		switch sc.s[i] {
		case '"':
			end, ok := sc.stringEnd(i)
			if !ok {
				return 0, false
			}
			i = end - 1
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i + 1, true
			}
		}
	}
	sc.openParen = true
	return 0, false
}

// word reads the key-like word at s[i]: letters, digits, '_', '.' and
// '-', with a terminated quoted section at its start or after a dot taken
// in unquoted. A word that ends in ".(" is a key group and comes back as
// one word per member. It also returns whether any section was quoted and
// the offset just past what it read.
func (sc *scanner) word(i int) (words []string, quoted bool, end int) {
	s := sc.s
	var b strings.Builder
	// closed: a quoted section just ended, so only a dot carries on.
	closed := false
	for i < len(s) {
		c := s[i]
		// A hyphen belongs to the word on the terms key sets.
		hyphen := c == '-' && i+1 < len(s) && isWord(s[i+1])
		if c == '.' || (!closed && (isWord(c) || hyphen)) {
			b.WriteByte(c)
			closed = false
			i++
			continue
		}
		if c == '"' && (b.Len() == 0 || strings.HasSuffix(b.String(), ".")) {
			if end, ok := sc.stringEnd(i); ok {
				b.WriteString(unescape(s[i+1 : end-1]))
				quoted, closed = true, true
				i = end
				continue
			}
		}
		break
	}
	word := b.String()
	if i < len(s) && s[i] == '(' && strings.HasSuffix(word, ".") {
		// A plain group holds only bare keys and commas. Anything else
		// is left to the scan.
		j := i + 1
		for j < len(s) && (isWord(s[j]) || strings.IndexByte(".-, \t\r\n", s[j]) >= 0) {
			j++
		}
		if j < len(s) && s[j] == ')' {
			var out []string
			for _, tail := range strings.Split(s[i+1:j], ",") {
				if tail = strings.TrimSpace(tail); tail != "" {
					out = append(out, word+tail)
				}
			}
			if len(out) > 0 {
				return out, quoted, j + 1
			}
		}
	}
	return []string{word}, quoted, i
}
