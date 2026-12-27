package shellhistory

import (
	"strconv"
	"strings"
)

const bashHistoryRC = `# mterm session-only Bash command history integration.
__mterm_rc_self=${BASH_SOURCE[0]-}
[[ -n $__mterm_rc_self ]] && command rm -f -- "$__mterm_rc_self"

if [[ -r /etc/profile ]]; then
  . /etc/profile
fi
if [[ -r ${HOME-}/.bash_profile ]]; then
  . "${HOME-}/.bash_profile"
elif [[ -r ${HOME-}/.bash_login ]]; then
  . "${HOME-}/.bash_login"
elif [[ -r ${HOME-}/.profile ]]; then
  . "${HOME-}/.profile"
fi

__mterm_history_token='__MTERM_TOKEN__'
__mterm_history_pending=
__mterm_history_emit=

__mterm_history_accept() {
  local line=${READLINE_LINE-}
  [[ -n $line && $line == *[![:space:]]* ]] || return 0
  if [[ -n $__mterm_history_pending ]]; then
    __mterm_history_pending+=$'\n'$line
  else
    __mterm_history_pending=$line
  fi
  __mterm_history_prepare
}

__mterm_history_prepare() {
  local command=$__mterm_history_pending quoted LC_ALL=C
  __mterm_history_emit=
  (( ${#command} > 0 && ${#command} <= __MTERM_MAX__ )) || return 0
  printf -v quoted '%q' "$command"
  printf -v __mterm_history_emit '\033]6973;mterm;history;%s;%s\a' "$__mterm_history_token" "$quoted"
}

__mterm_history_clear() {
  local status=$?
  __mterm_history_pending=
  __mterm_history_emit=
  return "$status"
}

if [[ $(declare -p PROMPT_COMMAND 2>/dev/null) == "declare -a"* ]]; then
  PROMPT_COMMAND=(__mterm_history_clear "${PROMPT_COMMAND[@]}")
else
  PROMPT_COMMAND="__mterm_history_clear${PROMPT_COMMAND:+$'\n'$PROMPT_COMMAND}"
fi

PS0='${__mterm_history_emit}'"${PS0-}"

__mterm_history_bind() {
  local map
  for map in emacs vi-insert vi-command; do
    bind -m "$map" -x '"\C-x\C-h": __mterm_history_accept' 2>/dev/null || :
    bind -m "$map" '"\C-x\C-a": accept-line' 2>/dev/null || :
    bind -m "$map" '"\C-m": "\C-x\C-h\C-x\C-a"' 2>/dev/null || :
    bind -m "$map" '"\C-j": "\C-x\C-h\C-x\C-a"' 2>/dev/null || :
  done
  unset -f __mterm_history_bind
}
__mterm_history_bind
`

// BashBootstrap returns the SSH command that starts a Bash session with a
// temporary, self-deleting history integration rcfile.
func BashBootstrap(token string) string {
	if !ValidToken(token) {
		return ""
	}
	rc := strings.ReplaceAll(bashHistoryRC, "__MTERM_TOKEN__", token)
	rc = strings.ReplaceAll(rc, "__MTERM_MAX__", strconv.Itoa(MaxCommandBytes))
	return `if [ -n "${BASH_VERSION-}" ]; then
  __mterm_rc=$(mktemp "${TMPDIR:-/tmp}/mterm-bash.XXXXXX") || exec "${BASH:-bash}" --login -i
  if cat > "$__mterm_rc" <<'__MTERM_BASH_RC__'
` + rc + `__MTERM_BASH_RC__
  then
    exec "${BASH:-bash}" --noprofile --rcfile "$__mterm_rc" -i
  fi
  command rm -f -- "$__mterm_rc"
  exec "${BASH:-bash}" --login -i
fi
exec "${SHELL:-/bin/sh}" -l
`
}
