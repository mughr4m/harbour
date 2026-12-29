# Logo and colors

The logo files are in [`assets/brand/`](../assets/brand/).

| File | What it shows |
|---|---|
| `iconmark.svg` | The icon |
| `wordmark.svg` | The name |
| `brandmark.svg` | The icon and the name in one line |

The files contain no colors. They are black until the page that shows them sets a color, so there is one file for every background. Do not save a colored copy.

The README is the only exception, because GitHub cannot color a picture. `make readme-logo` creates its two copies in `assets/readme/`, one for the light theme and one for the dark theme. Change `brandmark.svg` and run the command again, and never edit the copies.

## Colors

| Name | Value |
|---|---|
| Blue | `#1F3DFF` |
| Navy | `#1B0B4D` |
| Pale | `#E8EDFF` |
| Black | `#000000` |
| White | `#FFFFFF` |

The color of each part depends on the background:

| Background | Name | Icon |
|---|---|---|
| Blue | Pale | Navy |
| Black | Pale | Blue |
| White | Navy | Blue |

## Use on a web page

Put the content of the file into the page, because a file in an `img` element cannot take a color from outside. The two parts of `brandmark.svg` already have the classes `iconmark` and `wordmark`. Add the class yourself when you use one of the other files.

```css
.on-blue  { background: #1F3DFF; --name: #E8EDFF; --icon: #1B0B4D; }
.on-black { background: #000000; --name: #E8EDFF; --icon: #1F3DFF; }
.on-white { background: #FFFFFF; --name: #1B0B4D; --icon: #1F3DFF; }

.wordmark { color: var(--name); }
.iconmark { color: var(--icon); }
```

Give the logo a text for screen readers, such as `role="img"` and `aria-label="Harbour"` on the `svg` element.
