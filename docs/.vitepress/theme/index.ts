import DefaultTheme from 'vitepress/theme'
import { withBase } from 'vitepress'
import MonetEditor from './components/MonetEditor.vue'
import GachaSimulator from './components/GachaSimulator.vue'
import SupporterWall from './components/SupporterWall.vue'
import './styles.css'
import './tooling.css'

export default {
  extends: DefaultTheme,
  enhanceApp({ app }) {
    // markdown 中的原始 HTML 不会自动补 base，模板里用 $withBase 处理
    app.config.globalProperties.$withBase = withBase
    app.component('MonetEditor', MonetEditor)
    app.component('GachaSimulator', GachaSimulator)
    app.component('SupporterWall', SupporterWall)
  }
}
