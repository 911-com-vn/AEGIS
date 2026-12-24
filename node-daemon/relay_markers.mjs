// node-daemon/relay_markers.mjs — F17-Δ9 #58:
// Tag relay events with their transport origin marker.

export function attachTransportMarker(event, transport = 'nats') {
  return {
    ...event,
    _meta: {
      ...(event?._meta && typeof event._meta === 'object' ? event._meta : {}),
      transport,
    },
  };
}
