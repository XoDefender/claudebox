package ops

import "strings"

// CourseGuide — адрес инструкции курса по регистрации и оплате Claude. Его
// задаёт сборка релиза: tools/build берёт CLAUDEBOX_COURSE_GUIDE, в GitHub —
// переменная репозитория с тем же именем. Пусто — программа отсылает к
// инструкции курса без ссылки.
var CourseGuide = ""

// courseGuideNote — «как оплатить — в инструкции курса[: ссылка]».
func courseGuideNote(what string) string {
	if u := strings.TrimSpace(CourseGuide); u != "" {
		return what + " — в инструкции курса: " + u
	}
	return what + " — в инструкции курса"
}
