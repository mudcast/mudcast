import { mount } from "svelte";
import "./styles/tokens.css";
import "./styles/views.css";
import "../../shared/chrome.css";
import App from "./App.svelte";
import DemoView from "./lib/components/DemoView.svelte";
import { isDemoPath } from "./lib/demo";

const target = document.getElementById("app");
if (target) {
  if (isDemoPath(window.location.pathname) || (location.pathname === "/" && location.search === "?demo=1")) mount(DemoView, { target });
  else mount(App, { target });
}
