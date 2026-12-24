// Loads sim.wasm once and resolves when the Go side has installed `lsw`.
let loading: Promise<void> | null = null;

export function loadWasm(): Promise<void> {
  if (!loading) {
    loading = (async () => {
      const go = new window.Go();
      const ready = new Promise<void>((resolve) => (window.lswReady = resolve));
      const result = await WebAssembly.instantiateStreaming(fetch("sim.wasm"), go.importObject);
      void go.run(result.instance);
      await ready;
    })();
  }
  return loading;
}
