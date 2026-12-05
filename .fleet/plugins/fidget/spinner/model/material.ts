/** What the spinner's parts are made of. The numbers are a vertex's `material`. */
export const Material = {
  /** The coloured body. */
  Body: 0,
  /** The bearings' races. */
  Steel: 1,
  /** The bearings' dark shields. */
  Shield: 2,
  /** The finger caps in the middle. */
  Cap: 3,
} as const;

/** How many materials there are. */
export const MATERIAL_COUNT = 4;
