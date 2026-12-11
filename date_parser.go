package pekodex

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	digitsOnlyRe     = regexp.MustCompile(`^\d{9,13}$`)
	cjkDateRe        = regexp.MustCompile(`^(\d{4})\s*年\s*(\d{1,2})\s*月\s*(\d{1,2})\s*日(?:\s+(\d{1,2}):(\d{2})(?::(\d{2}))?)?$`)
	ymdNumericRe     = regexp.MustCompile(`^(\d{4})[./-](\d{1,2})[./-](\d{1,2})(?:[T\s]+(\d{1,2}):(\d{2})(?::(\d{2}))?)?$`)
	dmyOrMdyRe       = regexp.MustCompile(`^(\d{1,2})[./-](\d{1,2})[./-](\d{4})(?:[T\s]+(\d{1,2}):(\d{2})(?::(\d{2}))?)?$`)
	trailingTimeRe   = regexp.MustCompile(`(?i)(?:[T\s,]+)(\d{1,2}):(\d{2})(?::(\d{2}))?(?:\s*(am|pm))?$`)
	ordinalSuffixRe  = regexp.MustCompile(`(?i)^(\d{1,2})(?:st|nd|rd|th|er|e|o|º|°)$`)
	compactRelNumRe  = regexp.MustCompile(`(\d+)([a-zа-яё]+)`)
	relNumberRe      = regexp.MustCompile(`\b(\d+)\b`)
	singularArtRe    = regexp.MustCompile(`\b(a|an|un|una|um|uma|une|ein|eine|einem|einer)\b`)
	trailingPunctRe  = regexp.MustCompile(`[,!?.]+$`)
	multiWhitespaceR = regexp.MustCompile(`\s+`)
)

var dateAccentReplacer = strings.NewReplacer(
	"á", "a", "à", "a", "â", "a", "ã", "a", "ä", "a", "å", "a",
	"ç", "c",
	"é", "e", "è", "e", "ê", "e", "ë", "e",
	"í", "i", "ì", "i", "î", "i", "ï", "i",
	"ñ", "n",
	"ó", "o", "ò", "o", "ô", "o", "õ", "o", "ö", "o",
	"ú", "u", "ù", "u", "û", "u", "ü", "u",
	"ё", "е",
)

var dateTokenPunctReplacer = strings.NewReplacer(
	",", " ",
	".", " ",
	"-", " ",
	"/", " ",
	"'", " ",
)

var dateConnectorStopwords = map[string]struct{}{
	"de": {}, "del": {}, "d": {}, "du": {}, "of": {}, "г": {}, "года": {},
}

var localizedMonthAliases = map[string]time.Month{
	// January (EN, PT, ES, FR, DE, IT, RU)
	"jan": time.January, "january": time.January, "janeiro": time.January,
	"ene": time.January, "enero": time.January, "janv": time.January,
	"janvier": time.January, "gen": time.January, "gennaio": time.January,
	"januar": time.January, "янв": time.January, "январь": time.January, "января": time.January,
	// February
	"feb": time.February, "february": time.February, "fev": time.February,
	"fevereiro": time.February, "febrero": time.February, "fevr": time.February,
	"fevrier": time.February, "febb": time.February, "febbraio": time.February,
	"februar": time.February, "фев": time.February, "февр": time.February,
	"февраль": time.February, "февраля": time.February,
	// March
	"mar": time.March, "march": time.March, "marco": time.March,
	"marzo": time.March, "mars": time.March, "marz": time.March,
	"maerz": time.March, "мар": time.March, "март": time.March, "марта": time.March,
	// April
	"apr": time.April, "april": time.April, "abr": time.April,
	"abril": time.April, "avr": time.April, "avril": time.April,
	"aprile": time.April, "апр": time.April, "апрель": time.April, "апреля": time.April,
	// May
	"may": time.May, "mai": time.May, "maio": time.May,
	"mayo": time.May, "mag": time.May, "maggio": time.May,
	"май": time.May, "мая": time.May,
	// June
	"jun": time.June, "june": time.June, "junho": time.June,
	"junio": time.June, "juin": time.June, "giu": time.June,
	"giugno": time.June, "juni": time.June, "июн": time.June, "июнь": time.June, "июня": time.June,
	// July
	"jul": time.July, "july": time.July, "julho": time.July,
	"julio": time.July, "juil": time.July, "juillet": time.July,
	"lug": time.July, "luglio": time.July, "juli": time.July,
	"июл": time.July, "июль": time.July, "июля": time.July,
	// August
	"aug": time.August, "august": time.August, "ago": time.August,
	"agosto": time.August, "aout": time.August,
	"авг": time.August, "август": time.August, "августа": time.August,
	// September
	"sep": time.September, "sept": time.September, "september": time.September,
	"set": time.September, "sett": time.September, "setembro": time.September,
	"septiembre": time.September, "septembre": time.September, "settembre": time.September,
	"сен": time.September, "сент": time.September, "сентябрь": time.September, "сентября": time.September,
	// October
	"oct": time.October, "october": time.October, "out": time.October,
	"outubro": time.October, "octubre": time.October, "octobre": time.October,
	"ott": time.October, "ottobre": time.October, "okt": time.October,
	"oktober": time.October, "окт": time.October, "октябрь": time.October, "октября": time.October,
	// November
	"nov": time.November, "november": time.November, "novembro": time.November,
	"noviembre": time.November, "novembre": time.November,
	"ноя": time.November, "нояб": time.November, "ноябрь": time.November, "ноября": time.November,
	// December
	"dec": time.December, "december": time.December, "dez": time.December,
	"dezembro": time.December, "diciembre": time.December, "dic": time.December,
	"dicembre": time.December, "decembre": time.December, "dezember": time.December,
	"дек": time.December, "декабрь": time.December, "декабря": time.December,
}

var justNowKeywords = map[string]struct{}{
	"just now": {}, "now": {}, "agora": {}, "agora mesmo": {},
	"ahora": {}, "ahora mismo": {}, "maintenant": {}, "a l'instant": {},
	"gerade eben": {}, "jetzt": {}, "adesso": {}, "ora": {},
	"только что": {}, "сейчас": {},
}

var todayKeywords = map[string]struct{}{
	"today": {}, "hoje": {}, "hoy": {}, "aujourd'hui": {},
	"heute": {}, "oggi": {}, "сегодня": {},
}

var yesterdayKeywords = map[string]struct{}{
	"yesterday": {}, "ontem": {}, "ayer": {}, "hier": {},
	"gestern": {}, "ieri": {}, "вчера": {},
}

var relativeMarkers = []string{
	"ago", "atras", "ha ", "hace ", "il y a ", "vor ", " fa", "назад",
}

type relativeUnit int

const (
	unitNone relativeUnit = iota
	unitSecond
	unitMinute
	unitHour
	unitDay
	unitWeek
	unitMonth
	unitYear
)

var relativeUnits = map[string]relativeUnit{
	// Seconds
	"s": unitSecond, "sec": unitSecond, "secs": unitSecond, "second": unitSecond, "seconds": unitSecond,
	"seg": unitSecond, "segundo": unitSecond, "segundos": unitSecond,
	"seconde": unitSecond, "secondes": unitSecond, "sekunde": unitSecond, "sekunden": unitSecond,
	"secondo": unitSecond, "secondi": unitSecond,
	"сек": unitSecond, "секунду": unitSecond, "секунды": unitSecond, "секунд": unitSecond,
	// Minutes
	"m": unitMinute, "min": unitMinute, "mins": unitMinute, "minute": unitMinute, "minutes": unitMinute,
	"minuto": unitMinute, "minutos": unitMinute, "minuten": unitMinute, "minuti": unitMinute,
	"мин": unitMinute, "минуту": unitMinute, "минуты": unitMinute, "минут": unitMinute,
	// Hours
	"h": unitHour, "hr": unitHour, "hrs": unitHour, "hour": unitHour, "hours": unitHour,
	"hora": unitHour, "horas": unitHour, "heure": unitHour, "heures": unitHour,
	"stunde": unitHour, "stunden": unitHour, "ora": unitHour, "ore": unitHour,
	"ч": unitHour, "час": unitHour, "часа": unitHour, "часов": unitHour,
	// Days
	"d": unitDay, "day": unitDay, "days": unitDay, "dia": unitDay, "dias": unitDay,
	"jour": unitDay, "jours": unitDay, "tag": unitDay, "tage": unitDay, "tagen": unitDay,
	"giorno": unitDay, "giorni": unitDay, "день": unitDay, "дня": unitDay, "дней": unitDay,
	// Weeks
	"w": unitWeek, "wk": unitWeek, "wks": unitWeek, "week": unitWeek, "weeks": unitWeek,
	"semana": unitWeek, "semanas": unitWeek, "semaine": unitWeek, "semaines": unitWeek,
	"woche": unitWeek, "wochen": unitWeek, "settimana": unitWeek, "settimane": unitWeek,
	"неделю": unitWeek, "недели": unitWeek, "недель": unitWeek,
	// Months
	"mo": unitMonth, "mos": unitMonth, "month": unitMonth, "months": unitMonth,
	"mes": unitMonth, "meses": unitMonth, "mois": unitMonth,
	"monat": unitMonth, "monate": unitMonth, "monaten": unitMonth,
	"mese": unitMonth, "mesi": unitMonth, "месяц": unitMonth, "месяца": unitMonth, "месяцев": unitMonth,
	// Years
	"y": unitYear, "yr": unitYear, "yrs": unitYear, "year": unitYear, "years": unitYear,
	"ano": unitYear, "anos": unitYear, "an": unitYear, "ans": unitYear,
	"jahr": unitYear, "jahre": unitYear, "jahren": unitYear,
	"anno": unitYear, "anni": unitYear, "год": unitYear, "года": unitYear, "лет": unitYear,
}

// ParseDateWithOptions parses ISO-8601, Unix epochs, numeric slash/dot/dash dates,
// localized month names (EN, PT, ES, FR, DE, IT, RU), and multilingual relative dates.
func ParseDateWithOptions(v any, dateOrder string, now time.Time) *time.Time {
	if v == nil {
		return nil
	}
	if t, ok := v.(time.Time); ok {
		u := t.UTC()
		return &u
	}
	if f, ok := toFloat(v); ok {
		return epochToTime(int64(f))
	}

	s := strings.TrimSpace(toString(v))
	if s == "" {
		return nil
	}

	// 1. Pure numeric string epoch
	if digitsOnlyRe.MatchString(s) {
		if n, err := strconv.ParseInt(s, 10, 64); err == nil {
			return epochToTime(n)
		}
	}

	// 2. Direct ISO-8601 / RFC3339
	isoLayouts := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05",
	}
	for _, layout := range isoLayouts {
		if t, err := time.Parse(layout, s); err == nil {
			u := t.UTC()
			return &u
		}
	}

	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}

	// 3. Multilingual relative dates and keywords
	if rel := parseRelativeDate(s, now); rel != nil {
		return rel
	}

	// 4. CJK numeric dates
	if m := cjkDateRe.FindStringSubmatch(s); m != nil {
		return buildValidatedUTC(
			atoiSafe(m[1]), atoiSafe(m[2]), atoiSafe(m[3]),
			atoiSafe(m[4]), atoiSafe(m[5]), atoiSafe(m[6]),
		)
	}

	// 5. Numeric YMD: 2025/05/19, 2025.05.19, 2025-05-19
	if m := ymdNumericRe.FindStringSubmatch(s); m != nil {
		return buildValidatedUTC(
			atoiSafe(m[1]), atoiSafe(m[2]), atoiSafe(m[3]),
			atoiSafe(m[4]), atoiSafe(m[5]), atoiSafe(m[6]),
		)
	}

	// 6. Numeric DMY/MDY: 29/03/2019, 03/29/2019, 29.03.2019
	if m := dmyOrMdyRe.FindStringSubmatch(s); m != nil {
		first := atoiSafe(m[1])
		second := atoiSafe(m[2])
		year := atoiSafe(m[3])
		preferMDY := strings.EqualFold(strings.TrimSpace(dateOrder), "mdy")

		var day, month int
		switch {
		case first > 12 && second <= 12:
			day, month = first, second
		case second > 12 && first <= 12:
			month, day = first, second
		case preferMDY:
			month, day = first, second
		default:
			day, month = first, second
		}
		return buildValidatedUTC(year, month, day, atoiSafe(m[4]), atoiSafe(m[5]), atoiSafe(m[6]))
	}

	// 7. Localized month-name dates
	return parseLocalizedMonthDate(s)
}

func epochToTime(v int64) *time.Time {
	if v <= 0 {
		return nil
	}
	if v > 1_000_000_000_000 {
		t := time.UnixMilli(v).UTC()
		return &t
	}
	t := time.Unix(v, 0).UTC()
	return &t
}

func parseLocalizedMonthDate(raw string) *time.Time {
	working := strings.TrimSpace(raw)
	var hour, minute, second int

	if m := trailingTimeRe.FindStringSubmatchIndex(working); m != nil {
		sub := trailingTimeRe.FindStringSubmatch(working)
		hour = atoiSafe(sub[1])
		minute = atoiSafe(sub[2])
		second = atoiSafe(sub[3])
		meridiem := strings.ToLower(sub[4])
		if meridiem == "pm" && hour < 12 {
			hour += 12
		}
		if meridiem == "am" && hour == 12 {
			hour = 0
		}
		working = strings.TrimSpace(working[:m[0]])
	}

	tokens := normalizeDateTokens(working)
	if len(tokens) != 3 {
		return nil
	}

	// Month Day Year
	if month, ok := localizedMonthAliases[tokens[0]]; ok {
		if day, okD := parseDayToken(tokens[1]); okD {
			if year, okY := parseYearToken(tokens[2]); okY {
				return buildValidatedUTC(year, int(month), day, hour, minute, second)
			}
		}
	}

	// Day Month Year or Year Month Day
	if month, ok := localizedMonthAliases[tokens[1]]; ok {
		if day, okD := parseDayToken(tokens[0]); okD {
			if year, okY := parseYearToken(tokens[2]); okY {
				return buildValidatedUTC(year, int(month), day, hour, minute, second)
			}
		}
		if year, okY := parseYearToken(tokens[0]); okY {
			if day, okD := parseDayToken(tokens[2]); okD {
				return buildValidatedUTC(year, int(month), day, hour, minute, second)
			}
		}
	}

	return nil
}

func parseRelativeDate(raw string, now time.Time) *time.Time {
	normalized := dateAccentReplacer.Replace(strings.ToLower(strings.TrimSpace(raw)))
	normalized = trailingPunctRe.ReplaceAllString(normalized, "")
	normalized = strings.TrimSpace(multiWhitespaceR.ReplaceAllString(normalized, " "))
	if normalized == "" {
		return nil
	}

	if _, ok := justNowKeywords[normalized]; ok {
		t := now
		return &t
	}
	if _, ok := todayKeywords[normalized]; ok {
		t := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
		return &t
	}
	if _, ok := yesterdayKeywords[normalized]; ok {
		y := now.AddDate(0, 0, -1)
		t := time.Date(y.Year(), y.Month(), y.Day(), 0, 0, 0, 0, time.UTC)
		return &t
	}

	hasMarker := false
	for _, marker := range relativeMarkers {
		if strings.Contains(normalized, marker) {
			hasMarker = true
			break
		}
	}
	if !hasMarker {
		return nil
	}

	spaced := compactRelNumRe.ReplaceAllString(normalized, "$1 $2")
	amount := -1
	if m := relNumberRe.FindStringSubmatch(spaced); m != nil {
		if n, err := strconv.Atoi(m[1]); err == nil {
			amount = n
		}
	} else if singularArtRe.MatchString(spaced) {
		amount = 1
	}
	if amount < 0 {
		return nil
	}

	unit := detectRelativeUnit(spaced)
	if unit == unitNone {
		return nil
	}

	var t time.Time
	switch unit {
	case unitSecond:
		t = now.Add(-time.Duration(amount) * time.Second)
	case unitMinute:
		t = now.Add(-time.Duration(amount) * time.Minute)
	case unitHour:
		t = now.Add(-time.Duration(amount) * time.Hour)
	case unitDay:
		t = now.Add(-time.Duration(amount) * 24 * time.Hour)
	case unitWeek:
		t = now.Add(-time.Duration(amount*7) * 24 * time.Hour)
	case unitMonth:
		t = now.Add(-time.Duration(amount*30) * 24 * time.Hour)
	case unitYear:
		t = now.Add(-time.Duration(amount*365) * 24 * time.Hour)
	default:
		return nil
	}
	return &t
}

func detectRelativeUnit(spaced string) relativeUnit {
	tokens := strings.Fields(spaced)
	for _, token := range tokens {
		if len([]rune(token)) == 1 {
			continue
		}
		if u, ok := relativeUnits[token]; ok {
			return u
		}
	}
	for i := 1; i < len(tokens); i++ {
		if len([]rune(tokens[i])) != 1 {
			continue
		}
		if _, err := strconv.Atoi(tokens[i-1]); err != nil {
			continue
		}
		if u, ok := relativeUnits[tokens[i]]; ok {
			return u
		}
	}
	return unitNone
}

func normalizeDateTokens(raw string) []string {
	s := dateAccentReplacer.Replace(strings.ToLower(strings.TrimSpace(raw)))
	s = dateTokenPunctReplacer.Replace(s)
	fields := strings.Fields(s)
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		if _, skip := dateConnectorStopwords[f]; skip {
			continue
		}
		out = append(out, f)
	}
	return out
}

func parseDayToken(token string) (int, bool) {
	if n, err := strconv.Atoi(token); err == nil && n >= 1 && n <= 31 {
		return n, true
	}
	if m := ordinalSuffixRe.FindStringSubmatch(token); m != nil {
		if n, err := strconv.Atoi(m[1]); err == nil && n >= 1 && n <= 31 {
			return n, true
		}
	}
	return 0, false
}

func parseYearToken(token string) (int, bool) {
	if len(token) != 4 {
		return 0, false
	}
	if n, err := strconv.Atoi(token); err == nil && n >= 1900 && n <= 2199 {
		return n, true
	}
	return 0, false
}

func buildValidatedUTC(year, month, day, hour, minute, second int) *time.Time {
	if year < 1900 || year > 2199 || month < 1 || month > 12 || day < 1 || day > 31 {
		return nil
	}
	if hour < 0 || hour > 23 || minute < 0 || minute > 59 || second < 0 || second > 59 {
		return nil
	}
	t := time.Date(year, time.Month(month), day, hour, minute, second, 0, time.UTC)
	if t.Year() != year || int(t.Month()) != month || t.Day() != day {
		return nil
	}
	return &t
}

func atoiSafe(s string) int {
	if s == "" {
		return 0
	}
	n, _ := strconv.Atoi(s)
	return n
}
