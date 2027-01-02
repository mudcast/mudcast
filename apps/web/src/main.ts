import { mount } from "svelte";
import "./styles/tokens.css";
import "./styles/views.css";
import "../../shared/chrome.css";
import App from "./App.svelte";
import DemoView from "./lib/components/DemoView.svelte";
import { isDemoRoute } from "./lib/demo";

const target = document.getElementById("app");
if (target) {
  if (isDemoRoute(window.location.pathname, window.location.search)) mount(DemoView, { target });
  else mount(App, { target });
}
