# ADR 0024: Nominal geometry — a declared box model for an engine with no layout

Date: 2026-11-28
Status: accepted (amends the "element geometry" non-goal in ADR 0007 and Phase 21)

## Context

unblink has no layout engine and never will (ADR 0007). Page scripts still ask
for geometry all the time: `getBoundingClientRect`, `offsetWidth`, `getClientRects`,
`offsetParent`, ResizeObserver and IntersectionObserver entries. Until now every
element except `<html>` and `<body>` answered with an empty box (all zeros,
`offsetParent` null, no client rects). This was described as an "honest constant
stub".

It was not honest. On the web platform an empty box is a specific answer: the
element generates no box, so it is not rendered. Page code reads it that way:

- jQuery's `:visible` (`offsetWidth || offsetHeight || getClientRects().length`)
  was false for every element;
- a chart that waits for its container to have a size never drew (owid's Grapher);
- `offsetParent === null` is a common "is it hidden?" test, and it said yes for
  everything.

The engine also contradicted itself. Its IntersectionObserver reported every
observed element fully in view, with a zero-size rect.

So the question was how to answer geometry without pretending to have a layout.

## Decision

Geometry follows one declared, deterministic model (`internal/js/geometry.go`):

1. **`<html>` and `<body>`** are the viewport: 1280×720 at (0, 0), the same
   truthful constant `innerWidth`/`innerHeight`/`matchMedia` use (Phase 21).
2. **Every other element that would be rendered** is a block as wide as the
   viewport and of **no height**, at the viewport's top-left corner:
   (0, 0, 1280, 0), with one client rect. Its `offsetParent` is the body.
3. **An element that would not be rendered** has an empty box, no client rects
   and a null `offsetParent`. "Would not be rendered" is judged from the tree
   the way `innerText` judges it: metadata and script elements, `hidden`, inline
   `display:none`, a closed `<dialog>`, `<audio>` without controls, the content
   of a closed `<details>` other than its summary, and anything detached.
4. **The observers agree.** A ResizeObserver entry is 1280×0 for a rendered
   target and 0×0 otherwise. An IntersectionObserver target with a box
   intersects with ratio 1 (the standard's rule for a zero-area target that
   intersects). One without a box does not intersect. The root bounds are the
   viewport.

What makes this honest rather than a fake layout:

- **It claims only what the engine knows.** The one fact the tree gives is
  whether an element is rendered at all, and the model reports exactly that.
  Every rendered box is identical, so no value reads as a measurement of that
  element. Plausible per-element numbers would imply a layout that does not
  exist.
- **It is one story.** Every geometry API, and both observers, answer from the
  same predicate. Page code that cross-checks them finds them consistent.
- **It is disclosed.** This ADR; the MCP server's initialisation instructions,
  which tell every client the engine has no layout and what page scripts see;
  and the user agent, which carries the `unblink` token.

Hit testing (`elementFromPoint`) still answers with the root boxes only. With
every box the same, which element is on top would be decided by paint order
alone, and that is a layout fact the engine does not have.

## Why no height

A box as tall as the viewport was implemented first and measured on the
real-page corpus. It let owid's chart draw: 0.97 recall with a 20 s budget,
though at the default budget the now-visible related charts made the render too
slow, 0.34. It also broke virtualised content. A code editor or virtualised list
divides its visible height by each line's height, decided that one
viewport-tall line fitted, and rendered only that line. lit.dev's code sample
lost its body (0.974 → 0.912), and so did react.dev's Sandpack samples
(0.989 → 0.958). Height is what a virtualiser uses to decide how much to show.
With no height, every item fits, which is what an engine that hands the whole
page to an agent wants. Content behind a height check stays out of reach: that
is the price of not inventing a measurement.

## Consequences

- Visibility tests in page code now distinguish rendered from hidden elements,
  as in a browser.
- Measured on the corpus, same captures: no page's recall changed by more than
  run-to-run noise. `owid-life-expectancy` stays at 0.252, because its chart needs
  a height. Corpus-gaps lists it as a ceiling under this model.
- A virtualiser that divides by a width (a grid that computes columns from its
  container) now sees 1280 instead of 0.
- `getComputedStyle` is still empty for every property, and `Range` geometry is
  still empty. A future change to either must keep the one-story rule.
