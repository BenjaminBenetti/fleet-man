/** Lays a square of table under the spinner, from the vertex's number alone. */
export const SHADOW_VERTEX = /* glsl */ `#version 300 es
precision highp float;

uniform mat4 uViewProjection;
uniform float uExtent;

out vec2 vTable;

void main() {
  vec2 corner = vec2(float(gl_VertexID & 1), float(gl_VertexID >> 1)) * 2.0 - 1.0;
  vTable = corner * uExtent;
  gl_Position = uViewProjection * vec4(vTable.x, 0.0, vTable.y, 1.0);
}
`;

/**
 * The spinner's shadow on the table, worked out from its ground plan instead
 * of from its triangles: how far a point of the table is from the body's
 * outline tells how dark it is.
 *
 * ```
 *        outline
 *   ░░▒▒▓▓██████▓▓▒▒░░     dark under the body, fading over
 *      ◄──► softness       the distance the light spreads
 * ```
 *
 * Three shadows are laid over each other: a soft one pushed away from the
 * key lamp, a tight one right under the body, and a faint wide one around it.
 */
export const SHADOW_FRAGMENT = /* glsl */ `#version 300 es
precision highp float;
precision highp int;

in vec2 vTable;

uniform int uArms;
uniform float uLobeDistance;
uniform float uLobeRadius;
uniform float uWaistRadius;
uniform float uBoreRadius;
uniform float uExtent;
uniform float uStrength;
// Cosine and sine of the rotor's angle.
uniform vec2 uTurn;
// How far the soft shadow is pushed over the table, in mm.
uniform vec2 uOffset;

out vec4 outColor;

const float PI = 3.14159265358979;

// How far a point of the rotor's ground plan is from the body's outline, in
// mm: negative under the body.
float outline(vec2 p) {
  float sector = PI / float(uArms);
  float reach = length(p);
  // Right on the axis there is no angle to speak of.
  float around = reach > 0.0001 ? atan(p.y, p.x) : 0.0;
  float angle = mod(around + sector, 2.0 * sector) - sector;
  vec2 q = reach * vec2(cos(angle), sin(angle));
  float toLobe = length(q - vec2(uLobeDistance, 0.0));
  float lobe = toLobe - uLobeRadius;
  float hub = length(p) - uWaistRadius;
  // A smooth minimum fills the corner between hub and lobe, like the fillet.
  float k = 7.0;
  float h = clamp(0.5 + 0.5 * (hub - lobe) / k, 0.0, 1.0);
  float body = mix(hub, lobe, h) - k * h * (1.0 - h);
  return max(body, uBoreRadius - toLobe);
}

// The point of the table in the rotor's ground plan, whose y is world -z.
vec2 onRotor(vec2 table) {
  vec2 plan = vec2(table.x, -table.y);
  return vec2(plan.x * uTurn.x + plan.y * uTurn.y, -plan.x * uTurn.y + plan.y * uTurn.x);
}

void main() {
  float under = outline(onRotor(vTable));
  float thrown = outline(onRotor(vTable - uOffset));
  float soft = 1.0 - smoothstep(-4.0, 7.0, thrown);
  float contact = 1.0 - smoothstep(-2.0, 2.5, under);
  float wide = 1.0 - smoothstep(-6.0, 26.0, under);
  float shade = 0.55 * soft + 0.25 * contact + 0.20 * wide * wide;
  // Nothing may be left of it where the square of table ends.
  float edge = 1.0 - smoothstep(0.8, 1.0, max(abs(vTable.x), abs(vTable.y)) / uExtent);
  outColor = vec4(0.0, 0.0, 0.0, clamp(shade, 0.0, 1.0) * uStrength * edge);
}
`;
