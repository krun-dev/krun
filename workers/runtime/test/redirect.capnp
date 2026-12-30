using W = import "/workerd/workerd.capnp";

const config :W.Config = (
  services = [
    (name = "client", worker = (
      compatibilityDate = "2026-09-28",
      compatibilityFlags = ["nodejs_compat"],
      modules = [(name = "redirect.js", esModule = embed "redirect.js")],
      globalOutbound = (name = "origin")
    )),
    (name = "origin", worker = (
      compatibilityDate = "2026-09-28",
      modules = [(name = "redirect-origin.js", esModule = embed "redirect-origin.js")]
    ))
  ]
);
