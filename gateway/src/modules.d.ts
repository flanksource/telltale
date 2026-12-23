declare module "*.wasm" {
  const module: WebAssembly.Module;
  export default module;
}

declare module "*.cedar" {
  const policy: string;
  export default policy;
}
