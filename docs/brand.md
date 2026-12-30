# Logo and colors

The logo files are in [`assets/brand/`](../assets/brand/).

| File | What it shows |
|---|---|
| `iconmark.svg` | The icon, an anchor |
| `wordmark.svg` | The name, with "Continuous Integration & Delivery" below it. A small anchor takes the place of the "&" |

The icon and the name are used separately. Do not put them together as one logo. The small anchor is part of the name, so leave it where it is.

The files contain no colors. They are black until the page that shows them sets a color, so there is one file for every background. Do not save a colored copy.

The README is the only exception, because GitHub cannot color a picture. `make readme-logo` creates its two copies in `assets/readme/`, one for the light theme and one for the dark theme. Change `wordmark.svg` and run the command again, and never edit the copies.

## Colors

| Name | Value |
|---|---|
| Blue | `#466EFF` |
| Navy | `#1B0B4D` |
| Pale | `#E8EDFF` |
| Black | `#000000` |
| White | `#FFFFFF` |

The color of each part depends on the background:

| Background | Name | Icon, and the anchor in the name |
|---|---|---|
| Blue | Pale | Navy |
| Black | Pale | Blue |
| White | Navy | Blue |

## Use on a web page

Put the content of the file into the page, because a file in an `img` element cannot take a color from outside. Add the class `iconmark` or `wordmark` to the `svg` element.

```css
.on-blue  { background: #466EFF; --name: #E8EDFF; --icon: #1B0B4D; }
.on-black { background: #000000; --name: #E8EDFF; --icon: #466EFF; }
.on-white { background: #FFFFFF; --name: #1B0B4D; --icon: #466EFF; }

.wordmark { color: var(--name); }
.wordmark .anchor { fill: var(--icon); }
.iconmark { color: var(--icon); }
```

Give the logo a text for screen readers. On the `svg` element, use `role="img"` with `aria-label="Harbour"` for the icon, and with `aria-label="Harbour, Continuous Integration &amp; Delivery"` for the name.
