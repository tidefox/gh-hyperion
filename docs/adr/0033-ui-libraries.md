# 33. The libraries of the terminal UI

- Status: accepted
- Date: 2026-12-23

## Context

ADR 0027 let Bubbletea, Lip Gloss and bubblezone into the module, at their first major
version. ADR 0031 then made drawings the design. Two things in them were made by hand and
showed it: a text box with a drawn cursor, which does not blink, move or show an input method's
text as the terminal's own does, and a small markdown reader that printed a table as its raw
characters. Bubble Tea's second version puts the terminal's real cursor in the screen a program
returns, and a sister library holds a text box. Reading markdown well, with its tables, nesting
and half-written text, needs a real parser.

## Decision

1. The UI uses the second major version of **Bubble Tea**, **Lip Gloss** and **bubblezone**, and
   two more libraries: **Bubbles**, for its text box alone, and **goldmark**, to read the
   markdown a model writes, which the UI draws with its own parts. This replaces the list under
   "The first UI dependency" in ADR 0027; the rest of that section holds, so only `internal/tui`
   imports them. Glamour, which draws markdown itself, was tried and left out: it cuts the words
   of a table's header where a column is narrow, it returns coloured text that must be taken
   apart to lie on a surface, and it links code that loads images from files and the network,
   which the UI has no use for.
2. A new library must be under a permissive licence (MIT, BSD, ISC or Apache 2.0), with every
   module it brings. `THIRD_PARTY_NOTICES.md` lists the modules in the binary with their
   licences, and `scripts/notices.sh` writes it.
3. **The drawings are tested.** `docs/ui-design/` holds the drawn screens as text and colours.
   A test draws the same data with the real code and compares them cell by cell. A change to a
   drawn screen changes its drawing in the same pull request, or lists the difference in the
   test with its reason.

## Consequences

- The binary grows by a markdown parser. Code is not highlighted.
- A lane that builds a screen is held to a picture by a test, not by its reading of a text.
- The drawings cover one theme and two widths. Other widths, themes and states still need the
  golden files and a look at the screen.
