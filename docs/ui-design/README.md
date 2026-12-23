# The drawings of `hyp ui`

The six screens the UI was designed as, on a grid of 160 by 44 cells (narrow: 80 by 44), in the
Tidefox Blue theme and with made-up data. `internal/tui/draft_test.go` draws the same data with
the real code and compares the two cell by cell, so a change to a drawn screen changes its
drawing here in the same pull request.

| File | Holds |
|---|---|
| `NAME.png` | The picture. Look at it before you change the screen. |
| `NAME.txt` | The characters, one line per row. |
| `NAME.cells` | The colours, one line per row, as runs of `count text-colour[+bold] surface`, with the names of `docs/ui-design.md`. `-` is a run with no ink; a filled bar is a run on `blue`. |

To see the real screens: `HYP_UI_DRAFT_OUT=/some/dir go test -run TestDraft ./internal/tui`
writes each as text and as HTML. A place where a screen rightly differs from its drawing, such as
a sentence no data gives, is listed in the test with the reason.
