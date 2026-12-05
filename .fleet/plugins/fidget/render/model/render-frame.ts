import type { Mat4 } from "../math/mat4";
import type { Vec3 } from "../math/vec3";

/** How a material takes the light. */
export interface MaterialLook {
  /** Its colour, in linear RGB. */
  albedo: Vec3;
  /** 0 for plastic, 1 for metal. */
  metallic: number;
  /** 0 for a mirror, 1 for chalk. */
  roughness: number;
  /** How much it shows the streaks of a metal that was turned on a lathe. */
  brushed: number;
}

/** The colours and the light of the picture. */
export interface Appearance {
  /** A look for every material, by the material's number. */
  materials: readonly MaterialLook[];
  /** The light from above, in linear RGB. */
  sky: Vec3;
  /** The light that the table throws back, in linear RGB. */
  ground: Vec3;
  /** How strong sky and ground are. */
  ambient: number;
  /** How strong the lamps are. */
  lamps: number;
  /** How dark the shadow on the table is, from 0 to 1. */
  shadow: number;
}

/** The measures of the spinner that its shadow is drawn from, in mm. */
export interface ShadowShape {
  arms: number;
  lobeDistance: number;
  lobeRadius: number;
  waistRadius: number;
  /** The radius of the holes through the outer bearings. */
  boreRadius: number;
  /** Half the side of the square of table the shadow may fall on. */
  extent: number;
}

/** All it takes to draw one frame. */
export interface RenderFrame {
  /** The matrix that takes the world to the picture. */
  viewProjection: Mat4;
  /** Where the eye is. */
  eye: Vec3;
  /**
   * The rotor's angle, in radians. More than one makes as many pictures, laid
   * over each other: the blur of a rotor that turns within the frame.
   */
  rotorAngles: readonly number[];
  /**
   * How much of the frame before to leave in the picture, from 0 to 1. More
   * than 0 smooths a blur that this frame alone has too few pictures for; it
   * has to be 0 when anything but the rotor changed.
   */
  persistence: number;
  /** How high the middle of the body is above the table, in mm. */
  lift: number;
  appearance: Appearance;
  shadow: ShadowShape;
}
