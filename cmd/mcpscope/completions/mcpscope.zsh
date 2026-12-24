#compdef mcpscope
# Tab completion of mcpscope for zsh. Add this line to ~/.zshrc, after compinit if it is there:
#   source <(mcpscope completion zsh)

_mcpscope() {
  local line word files ret=1
  local -a found
  # The last word goes up to the cursor, and it may be empty.
  while IFS= read -r line; do
    if [[ $line == :files ]]; then
      files=1
      continue
    fi
    word=${${line%%$'\t'*}//:/\\:}
    [[ $line == *$'\t'* ]] && word+=":${line#*$'\t'}"
    found+=("$word")
  done < <(command "${${(Q)words[1]}/#\~\//$HOME/}" __complete "${(@Q)words[2,CURRENT-1]}" "${(Q)PREFIX}" 2>/dev/null)
  (( $#found )) && _describe -t values mcpscope found && ret=0
  [[ -n $files ]] && _files && ret=0
  return ret
}

if [[ $funcstack[1] == _mcpscope ]]; then # zsh loaded this file from $fpath
  _mcpscope "$@"
else
  (( $+functions[compdef] )) || { autoload -Uz compinit && compinit -i }
  compdef _mcpscope mcpscope
fi
