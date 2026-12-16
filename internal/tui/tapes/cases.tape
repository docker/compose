# The awkward cases on a real engine. Run from any directory (outputs land there); needs `make build`
# and the fixtures of internal/tui/testdata:  vhs path/to/cases.tape
Output cases.gif
Set Shell "bash"
Set FontFamily "JetBrains Mono"
Set FontSize 14
Set Width 1720
Set Height 900
Set Padding 12
Set Theme "Catppuccin Mocha"
Set TypingSpeed 40ms
Env COLORTERM "truecolor"

Hide
Type "export PATH=/workspace/bin:$PATH && cd /workspace/internal/tui/testdata/broken && clear"
Enter
Show
Type "docker-compose tui"
Enter
Sleep 2s
Screenshot invalid-list.png
Enter
Sleep 1500ms
Sleep 1s
Screenshot invalid-cockpit.png
Type "q"
Sleep 500ms
Hide
Type "cd ../build && clear"
Enter
Show
Type "docker-compose tui"
Enter
Sleep 1500ms
Enter
Sleep 1s
Type "U"
Sleep 6s
Screenshot build-failure.png
Type "q"
Sleep 500ms
Hide
Type "cd ../oneshot && docker compose up -d >/dev/null 2>&1; clear"
Enter
Sleep 8s
Show
Type "docker-compose tui"
Enter
Sleep 1500ms
Enter
Sleep 2s
Screenshot oneshot.png
Type "q"
Sleep 500ms
