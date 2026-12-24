# Tab completion of mcpscope for fish. Add this line to ~/.config/fish/config.fish:
#   mcpscope completion fish | source

function __mcpscope_complete
    set -l words (commandline -xpc 2>/dev/null)
    or set words (commandline -opc) # fish 3
    set -l current (commandline -ct)
    for line in (command $words[1] __complete $words[2..-1] "$current" 2>/dev/null)
        if test "$line" = ":files"
            __fish_complete_path "$current"
        else
            printf '%s\n' $line
        end
    end
end

complete -c mcpscope -f -a '(__mcpscope_complete)'
