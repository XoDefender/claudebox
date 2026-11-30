package ops

import (
	"context"
	"strings"

	"claudebox/internal/server"
)

// countries — названия стран по-русски (код ISO из служебной страницы Cloudflare).
var countries = map[string]string{
	"DE": "Германия", "NL": "Нидерланды", "FI": "Финляндия", "FR": "Франция", "GB": "Великобритания",
	"SE": "Швеция", "NO": "Норвегия", "DK": "Дания", "PL": "Польша", "CZ": "Чехия", "AT": "Австрия",
	"CH": "Швейцария", "BE": "Бельгия", "LU": "Люксембург", "IE": "Ирландия", "ES": "Испания",
	"PT": "Португалия", "IT": "Италия", "EE": "Эстония", "LV": "Латвия", "LT": "Литва",
	"RO": "Румыния", "BG": "Болгария", "HU": "Венгрия", "SK": "Словакия", "SI": "Словения",
	"HR": "Хорватия", "RS": "Сербия", "GR": "Греция", "CY": "Кипр", "MD": "Молдова",
	"GE": "Грузия", "AM": "Армения", "AZ": "Азербайджан", "TR": "Турция", "IL": "Израиль",
	"AE": "ОАЭ", "KZ": "Казахстан", "KG": "Киргизия", "UZ": "Узбекистан", "US": "США",
	"CA": "Канада", "JP": "Япония", "SG": "Сингапур", "KR": "Южная Корея", "IN": "Индия",
	"HK": "Гонконг", "CN": "Китай", "RU": "Россия", "BY": "Беларусь", "UA": "Украина",
	"IR": "Иран", "AU": "Австралия", "BR": "Бразилия", "MX": "Мексика", "IS": "Исландия",
}

// CountryName — «Германия (DE)»; неизвестный код — как есть.
func CountryName(code string) string {
	code = strings.ToUpper(strings.TrimSpace(code))
	if code == "" {
		return ""
	}
	if n, ok := countries[code]; ok {
		return n + " (" + code + ")"
	}
	return code
}

// timezones — часовой пояс браузера на сервере по стране сервера: сайты
// сверяют его со страной адреса.
var timezones = map[string]string{
	"DE": "Europe/Berlin", "NL": "Europe/Amsterdam", "FI": "Europe/Helsinki", "FR": "Europe/Paris",
	"GB": "Europe/London", "SE": "Europe/Stockholm", "NO": "Europe/Oslo", "DK": "Europe/Copenhagen",
	"PL": "Europe/Warsaw", "CZ": "Europe/Prague", "AT": "Europe/Vienna", "CH": "Europe/Zurich",
	"BE": "Europe/Brussels", "LU": "Europe/Luxembourg", "IE": "Europe/Dublin", "ES": "Europe/Madrid",
	"PT": "Europe/Lisbon", "IT": "Europe/Rome", "EE": "Europe/Tallinn", "LV": "Europe/Riga",
	"LT": "Europe/Vilnius", "RO": "Europe/Bucharest", "BG": "Europe/Sofia", "HU": "Europe/Budapest",
	"SK": "Europe/Bratislava", "SI": "Europe/Ljubljana", "HR": "Europe/Zagreb", "RS": "Europe/Belgrade",
	"GR": "Europe/Athens", "CY": "Asia/Nicosia", "MD": "Europe/Chisinau", "GE": "Asia/Tbilisi",
	"AM": "Asia/Yerevan", "AZ": "Asia/Baku", "TR": "Europe/Istanbul", "IL": "Asia/Jerusalem",
	"AE": "Asia/Dubai", "KZ": "Asia/Almaty", "KG": "Asia/Bishkek", "UZ": "Asia/Tashkent",
	"US": "America/New_York", "CA": "America/Toronto", "JP": "Asia/Tokyo", "SG": "Asia/Singapore",
	"KR": "Asia/Seoul", "IN": "Asia/Kolkata", "HK": "Asia/Hong_Kong", "IS": "Atlantic/Reykjavik",
	"AU": "Australia/Sydney", "BR": "America/Sao_Paulo", "MX": "America/Mexico_City",
}

// TimezoneFor — часовой пояс по коду страны; неизвестная страна — UTC.
func TimezoneFor(code string) string {
	if tz, ok := timezones[strings.ToUpper(code)]; ok {
		return tz
	}
	return "Etc/UTC"
}

// serverCountry — страна, из которой Claude видит сервер (loc= на служебной
// странице Cloudflare у claude.ai).
func serverCountry(ctx context.Context, srv server.Server) string {
	out, _ := server.Output(ctx, srv, `curl -sS --max-time 8 https://claude.ai/cdn-cgi/trace 2>/dev/null || true`)
	return traceLoc(out)
}

// traceLoc достаёт loc= из ответа служебной страницы.
func traceLoc(trace string) string {
	for _, f := range strings.Fields(trace) {
		if v, ok := strings.CutPrefix(f, "loc="); ok {
			return strings.ToUpper(v)
		}
	}
	return ""
}

// serverTZ — часовой пояс браузера на сервере; "" — страну узнать не
// удалось (тогда уже созданный браузер остаётся как есть).
func (o *Ops) serverTZ(ctx context.Context, srv server.Server) string {
	c := serverCountry(ctx, srv)
	if c == "" {
		return ""
	}
	return TimezoneFor(c)
}
