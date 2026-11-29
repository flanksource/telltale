import { createRoot } from "react-dom/client";
import "./styles.css";
import "@flanksource/clicky-ui/styles.css";
import Root from "./Root";

const root = document.getElementById("root");
if (!root) throw new Error("Missing application root");

createRoot(root).render(<Root />);
