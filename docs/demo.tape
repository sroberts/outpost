# The dashboard recording in the README. From the repository root:
#   vhs docs/demo.tape
# It starts a throwaway Outpost with four stand-in apps (docs/demo-setup.sh),
# records `outpost tui` against it, and stops it again.

Output docs/demo.gif

Require go

Set Shell "bash"
Set FontSize 14
Set Width 1200
Set Height 640
Set Padding 16
Set Theme "Builtin Dark"
Set TypingSpeed 60ms

Hide
Type `export PATH="$PWD:$PATH" OUTPOST_HOME="$(bash docs/demo-setup.sh start)" && clear`
Enter
Wait
Show

Type "outpost tui"
Sleep 400ms
Enter
Sleep 3s

# Services view: walk the list and zoom into one app's detail.
Tab
Sleep 2.5s
Down
Sleep 1s
Down
Sleep 1.5s
Type "z"
Sleep 3s
Type "z"
Sleep 1s

# Its log in a panel. (Escape would quit the dashboard; each key toggles.)
Type "l"
Sleep 3s
Type "l"
Sleep 1.5s

Sleep 500ms
Type "q"
Sleep 500ms

Hide
Type `bash docs/demo-setup.sh stop "$OUTPOST_HOME"`
Enter
Sleep 1s
