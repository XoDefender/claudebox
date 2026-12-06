package ops

import (
	"context"
	"errors"
	"strings"

	"claudebox/internal/server"
	"claudebox/internal/sshkeys"
)

// AddComputer добавляет на сервер открытый ключ нового компьютера — строку,
// которую показал claudebox setup на нём. Принимает только открытый ключ SSH
// (ed25519, rsa, ecdsa); повторная вставка не дублирует. added=false — такой
// ключ уже был.
func (o *Ops) AddComputer(ctx context.Context, srv server.Server, line string) (added bool, key string, err error) {
	norm, err := ComputerKey(line)
	if err != nil {
		return false, "", err
	}
	script := `set -eu
key="$(cat)"
blob="$(printf '%s\n' "$key" | awk '{print $2}')"
d="$HOME/.ssh"; f="$d/authorized_keys"
mkdir -p "$d"; chmod 700 "$d"; touch "$f"; chmod 600 "$f"
if awk -v b="$blob" '{for (i = 1; i <= NF; i++) if ($i == b) found = 1} END {exit !found}' "$f"; then
	echo "@@exists"
	exit 0
fi
if [ -s "$f" ] && [ -n "$(tail -c1 "$f")" ]; then echo >> "$f"; fi
printf '%s\n' "$key" >> "$f"
echo "@@added"`
	out, err := server.OutputIn(ctx, srv, script, strings.NewReader(norm))
	if err != nil {
		return false, "", serverProblem("Не удалось добавить ключ компьютера на сервер", err)
	}
	return hasEvent(out, "added"), norm, nil
}

// ComputerKey проверяет строку с ключом нового компьютера (до подключения к
// серверу) и возвращает её в обычном виде.
func ComputerKey(line string) (string, error) {
	norm, _, err := sshkeys.ParsePublicKey(line)
	if err != nil {
		if errors.Is(err, sshkeys.ErrNotPublicKey) {
			return "", &Problem{
				What: "Это не строка с ключом компьютера",
				Do:   "скопируй команду claudebox add-computer '…', которую показал новый компьютер, целиком (или строку ключа, которая начинается с ssh-ed25519)",
			}
		}
		return "", &Problem{What: capitalize(err.Error())}
	}
	return norm, nil
}
