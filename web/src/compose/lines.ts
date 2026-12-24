// The wire form of editor lines (SPEC §15.5): one <div> per line, readable by
// any mail client. A browser draws nothing for an empty block or for a <br>
// that ends one, so both carry one extra <br> outside the editor's model.

const inlineClose = "(?:</(?:strong|em|s|u|code|a|span)>)*";
const blockClose = "</(?:p|div|li|h[1-6])>";

/** toWire gives the editor's HTML the height the editor shows. */
export function toWire(html: string): string {
  return html.replace(
    new RegExp(`(<br>${inlineClose}|<(?:p|div|h[1-6])(?: [^<>]*)?>)(?=${blockClose})`, "g"),
    "$1<br>",
  );
}

/** dropEmptyDivs removes blocks that draw nothing, so they do not become lines. */
export function dropEmptyDivs(html: string): string {
  return html.replace(/<div(?: [^<>]*)?><\/div>/g, "");
}

/** fromWire is toWire's inverse, applied to HTML before the editor parses it. */
export function fromWire(html: string): string {
  return dropEmptyDivs(html).replace(new RegExp(`<br(?: [^<>]*)?/?>(?=${inlineClose}${blockClose})`, "g"), "");
}
