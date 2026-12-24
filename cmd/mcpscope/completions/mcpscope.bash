# Tab completion of mcpscope for bash. Add this line to ~/.bashrc:
#   eval "$(mcpscope completion bash)"

_mcpscope() {
  local typed=${COMP_LINE:0:COMP_POINT} breaks=${COMP_WORDBREAKS//[^=:]/}
  local words=() command current line word done=''
  read -a words <<<"$typed" # not COMP_WORDS, which splits --repo=web-app into three words
  [[ $typed == *[[:space:]] ]] && words+=("")
  command=${words[0]} current=${words[${#words[@]}-1]}
  [[ $command == "~/"* ]] && command=$HOME/${command#"~/"}
  # Bash replaces only what comes after the last = or :.
  [[ -n $breaks ]] && done=${current%"${current##*[$breaks]}"}
  COMPREPLY=()
  while IFS= read -r line; do
    word=${line%%$'\t'*}
    [[ $line != :files && $word == "$current"* ]] && COMPREPLY+=("${word#"$done"}")
  done < <("$command" __complete "${words[@]:1}" 2>/dev/null)
}

# Without a match, "default" completes file names.
complete -o default -F _mcpscope mcpscope
