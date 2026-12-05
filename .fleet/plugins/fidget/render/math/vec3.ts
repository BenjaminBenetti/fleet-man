/** A point or direction in 3D space, as `[x, y, z]`. */
export type Vec3 = readonly [number, number, number];

/**
 * Adds two vectors.
 *
 * @param a - The first vector.
 * @param b - The second vector.
 * @returns Their sum.
 */
export function add(a: Vec3, b: Vec3): Vec3 {
  return [a[0] + b[0], a[1] + b[1], a[2] + b[2]];
}

/**
 * Subtracts one vector from another.
 *
 * @param a - The vector to subtract from.
 * @param b - The vector to subtract.
 * @returns `a - b`.
 */
export function subtract(a: Vec3, b: Vec3): Vec3 {
  return [a[0] - b[0], a[1] - b[1], a[2] - b[2]];
}

/**
 * Multiplies a vector by a number.
 *
 * @param a - The vector.
 * @param factor - What to multiply every component by.
 * @returns The scaled vector.
 */
export function scale(a: Vec3, factor: number): Vec3 {
  return [a[0] * factor, a[1] * factor, a[2] * factor];
}

/**
 * The dot product of two vectors.
 *
 * @param a - The first vector.
 * @param b - The second vector.
 * @returns `a · b`.
 */
export function dot(a: Vec3, b: Vec3): number {
  return a[0] * b[0] + a[1] * b[1] + a[2] * b[2];
}

/**
 * The cross product of two vectors.
 *
 * @param a - The first vector.
 * @param b - The second vector.
 * @returns `a × b`, at right angles to both.
 */
export function cross(a: Vec3, b: Vec3): Vec3 {
  return [a[1] * b[2] - a[2] * b[1], a[2] * b[0] - a[0] * b[2], a[0] * b[1] - a[1] * b[0]];
}

/**
 * Scales a vector to length 1.
 *
 * @param a - The vector; one of length 0 is returned as it is.
 * @returns A vector of the same direction and unit length.
 */
export function normalize(a: Vec3): Vec3 {
  const length = Math.hypot(a[0], a[1], a[2]);
  return length > 0 ? scale(a, 1 / length) : a;
}

/**
 * Blends two vectors.
 *
 * @param a - The vector at `t = 0`.
 * @param b - The vector at `t = 1`.
 * @param t - How far to go from `a` to `b`.
 * @returns The blend.
 */
export function mix(a: Vec3, b: Vec3, t: number): Vec3 {
  return [a[0] + (b[0] - a[0]) * t, a[1] + (b[1] - a[1]) * t, a[2] + (b[2] - a[2]) * t];
}
