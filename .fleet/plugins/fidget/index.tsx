// The plugin's entry: fleet's GUI shows its default export as the pane "main".
//
//   pane/         the React pane: toolbar, stage, readout
//   engine/       the frame loop that ties the rest together
//   interaction/  pointer, wheel and keys → what happens to the spinner
//   spin/         how it turns: physics, the flick of a hand, records
//   view/         the eye: orbit camera, picking, motion blur samples
//   render/       the picture: WebGL renderer, shaders, vector maths
//   spinner/      the spinner's measures and its shape
//   mesh/         tools for making shapes: builder, lathe, triangulator
//   theme/        the theme's colours → the picture's colours and light
export { FidgetPane as default } from "./pane/component/fidget-pane";
