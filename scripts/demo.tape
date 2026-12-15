# scripts/demo.tape — records the budget demo with VHS
# (https://github.com/charmbracelet/vhs).
#
# Run it through scripts/record-demo.sh, which checks for an API key and
# compiles the example first. It writes assets/demo.gif for the README and
# assets/demo.mp4 for posting on social media.

Output assets/demo.gif
Output assets/demo.mp4

Require go

Set Shell "bash"
Set FontSize 18
Set Width 1100
Set Height 820
Set Padding 24
Set Theme "Catppuccin Mocha"
Set WindowBar Colorful
Set TypingSpeed 45ms

# Off camera: a plain prompt and an empty screen.
Hide
Type "export PS1='$ ' && clear"
Enter
Sleep 1s
Show

Sleep 500ms
Type "go run ./examples/budget-guardrail"
Sleep 700ms
Enter

# Real calls take a few seconds each, so wait for the last line rather
# than sleeping for a fixed time.
Wait+Screen@120s /never left the app/
Sleep 5s
