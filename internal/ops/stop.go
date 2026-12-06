package ops

import (
	"errors"
	"strings"
)

// StageStop — этап claudebox start остановился не сбоем. Missing — чего не
// хватает (подписки, подходящего адреса сервера); Left — ученик ушёл (закрыл
// вкладку или долго не возвращался), и чего не хватает, решает состояние.
// Печатается как Problem.
type StageStop struct {
	*Problem
	Missing Missing
	Left    bool
}

func (e *StageStop) Unwrap() error { return e.Problem }

func asStop(err error) *StageStop {
	var e *StageStop
	if errors.As(err, &e) {
		return e
	}
	return nil
}

// IsNoSubscription — остановка из-за того, что у аккаунта нет подписки.
func IsNoSubscription(err error) bool { return stopMissing(err) == MissingSubscription }

// IsRegionBlocked — остановка из-за того, что Claude не пускает адрес сервера.
func IsRegionBlocked(err error) bool { return stopMissing(err) == MissingRegion }

// IsStopped — этап остановлен, потому что ученик ушёл.
func IsStopped(err error) bool {
	e := asStop(err)
	return e != nil && e.Left
}

// stopMissing — чего не хватает по самой остановке; "" — по ней не понять.
func stopMissing(err error) Missing {
	if e := asStop(err); e != nil {
		return e.Missing
	}
	return ""
}

// regionAdvice — что делать, когда Claude не пускает адрес сервера.
const regionAdvice = "смени локацию сервера в панели провайдера или возьми сервер у другого провайдера; страны, где Claude доступен, — на anthropic.com/supported-countries"

// noSubscription — остановка «нет подписки»: это этап «Подписка».
func noSubscription(detail string) error {
	return &StageStop{Missing: MissingSubscription, Problem: &Problem{
		What:   "У аккаунта Claude нет подписки Pro или Max — без неё Claude Code не работает",
		Do:     "оформи подписку и продолжи: " + Cmd("start"),
		Detail: strings.TrimSpace(detail),
	}}
}

// regionBlocked — Claude не пускает адрес сервера (страна или сеть
// провайдера): входом и подпиской это не лечится, нужен другой сервер.
func regionBlocked(p *Problem) error { return &StageStop{Problem: p, Missing: MissingRegion} }

// studentLeft — ученик ушёл с этапа; claudebox start продолжит с него.
func studentLeft(what string) error {
	return &StageStop{Problem: &Problem{What: what, Do: "продолжить: " + Cmd("start")}, Left: true}
}
