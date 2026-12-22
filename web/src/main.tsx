import React from "react";
import ReactDOM from "react-dom/client";
import App from "./App";
import { ErrorBoundary } from "./components/error-boundary";
import "./index.css";
import { installGlobalErrorHandlers } from "./lib/logger";
import { restoreRepositoryReturn } from "./lib/repository-authorization";
import { normalizeResourceLocation } from "./lib/workspace-resources";

installGlobalErrorHandlers();
restoreRepositoryReturn();
normalizeResourceLocation();
try {
  document.documentElement.classList.toggle("dark", localStorage.getItem("krun.theme") === "dark");
} catch {
  document.documentElement.classList.remove("dark");
}
ReactDOM.createRoot(document.getElementById("root")!).render(
  <React.StrictMode>
    <ErrorBoundary>
      <App />
    </ErrorBoundary>
  </React.StrictMode>,
);
