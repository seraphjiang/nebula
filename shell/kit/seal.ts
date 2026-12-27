// Seals a Preact instance (R31-01): freezes `options` (the render hooks), Component and Component.prototype so no importer can observe or rewrite rendering.
// Preact assigns `instance.constructor = Type` and `instance.render = fn` on component instances; a frozen prototype would make those assignments throw
// ("override mistake"), so the prototype's own properties become accessors whose setter defines the property on the instance, as boot.js does for the built-ins.
export function sealPreact(P: { options: object; Component: { prototype: object } }): void {
  const proto = P.Component.prototype;
  for (const k of Object.getOwnPropertyNames(proto)) {
    const d = Object.getOwnPropertyDescriptor(proto, k);
    if (!d || !("value" in d) || !d.configurable) continue;
    const v = d.value;
    Object.defineProperty(proto, k, {
      get: () => v,
      set(this: object, x: unknown) {
        if (this === proto) throw new TypeError(`Cannot assign to read only property '${k}' of a sealed prototype`);
        Object.defineProperty(this, k, { value: x, writable: true, enumerable: false, configurable: true });
      },
      configurable: true,
    });
  }
  Object.freeze(P.options);
  Object.freeze(proto);
  Object.freeze(P.Component);
}
