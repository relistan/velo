declare module "*.css";

/** A raw CSS import (`?raw`) is the stylesheet's text, used by the token tests. */
declare module "*.css?raw" {
  const source: string;
  export default source;
}
