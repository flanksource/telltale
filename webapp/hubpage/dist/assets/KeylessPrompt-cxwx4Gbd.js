import{r as e}from"./rolldown-runtime-XKyaHtl9.js";import{t}from"./InternalThemeProvider-BZOpT41z.js";import{a as n}from"./shared-DLVu5MHD.js";import{t as r}from"./useDragGesture-DyWYnP6y.js";import{i}from"./react-runtime-C1iE8mnY.js";import{n as a}from"./EnvironmentContext-oWrcJDtD.js";import{H as o,f as s}from"./react-rKUawa0G.js";import{n as c,r as l,t as u}from"./emotion-react-jsx-runtime.browser.esm-DLkkFApK.js";import{Q as d}from"./customizables-BjUFf54x.js";import{t as f}from"./inert-BDYPA4FW.js";var p=e(i(),1),m=`clerk-keyless-prompt-corner`,h=`1.25rem`,g=20,_=10,v=.999,y=`transform 350ms cubic-bezier(0.34, 1.2, 0.64, 1)`,b=`translate3d(0px, 0px, 0)`,x={x:0,y:0};function S(e,t){let n=`bottom-right`,r=1/0;for(let[i,a]of Object.entries(t)){let t=e.x-a.x,o=e.y-a.y,s=Math.sqrt(t*t+o*o);s<r&&(r=s,n=i)}return n}function C(e){switch(e){case`top-left`:return{top:h,left:h};case`top-right`:return{top:h,right:h};case`bottom-left`:return{bottom:h,left:h};case`bottom-right`:return{bottom:h,right:h}}}var w=[`top-left`,`top-right`,`bottom-left`,`bottom-right`];function T(e){if(typeof window<`u`)try{localStorage.setItem(m,e)}catch{}}function E(e){return e/1e3*v/.0010000000000000009}function D(e){if(e.length<2)return x;let t=e[0],n=e[e.length-1],r=n.timestamp-t.timestamp;return r===0?x:{x:(n.position.x-t.position.x)/r*1e3,y:(n.position.y-t.position.y)/r*1e3}}function O(){let[e,t]=(0,p.useState)(`bottom-right`),[n,i]=(0,p.useState)(!1),[a,o]=(0,p.useState)(!1),[s,c]=(0,p.useState)(!1),l=(0,p.useRef)(null);(0,p.useEffect)(()=>{if(typeof window>`u`)c(!0);else try{let e=localStorage.getItem(m);e&&w.includes(e)&&t(e)}catch{}finally{c(!0)}},[]);let u=(0,p.useRef)(null),d=(0,p.useRef)({x:0,y:0}),f=(0,p.useRef)(x),h=(0,p.useRef)(0),v=(0,p.useRef)([]),O=(0,p.useRef)(null),k=(0,p.useCallback)(e=>{u.current&&(d.current=e,u.current.style.transform=`translate3d(${e.x}px, ${e.y}px, 0)`)},[]),A=(0,p.useCallback)(()=>{let t=u.current;if(!t)return{"top-left":x,"top-right":x,"bottom-left":x,"bottom-right":x};let n=O.current?.width??t.offsetWidth??0,r=O.current?.height??t.offsetHeight??0,i=window.innerWidth-document.documentElement.clientWidth;function a(e){let t=e.includes(`right`),a=e.includes(`bottom`);return{x:t?window.innerWidth-i-g-n:g,y:a?window.innerHeight-g-r:g}}let o=a(e);function s(e){let t=a(e);return{x:t.x-o.x,y:t.y-o.y}}return{"top-left":s(`top-left`),"top-right":s(`top-right`),"bottom-left":s(`bottom-left`),"bottom-right":s(`bottom-right`)}},[e]),j=(0,p.useCallback)(n=>{let r=u.current;if(!r)return;let i=n.translation.x-d.current.x,a=n.translation.y-d.current.y;if(Math.sqrt(i*i+a*a)<.5){T(n.corner),d.current=x,r.style.transition=``,r.style.transform=b,o(!1);return}let s=i=>{i.propertyName===`transform`&&(r.removeEventListener(`transitionend`,s),T(n.corner),n.corner===e?(d.current=x,r.style.transition=``,r.style.transform=b,o(!1)):(l.current=n.corner,t(n.corner)))};r.style.transition=y,r.addEventListener(`transitionend`,s),k(n.translation)},[k,e]);(0,p.useLayoutEffect)(()=>{if(l.current===e){let e=u.current;e&&(d.current=x,e.style.transition=``,e.style.transform=b,o(!1),l.current=null)}},[e]);let M=r({onDragStart:()=>{let e=u.current;e&&(O.current={width:e.offsetWidth,height:e.offsetHeight},f.current=d.current,v.current=[],h.current=Date.now(),e.style.transition=`none`,i(!0))},onDrag:e=>{let t={x:f.current.x+e.x,y:f.current.y+e.y};k(t);let n=Date.now();n-h.current>=_&&(v.current=[...v.current.slice(-4),{position:t,timestamp:n}],h.current=n)},onDragCancel:()=>{v.current=[],O.current=null,i(!1),u.current&&(u.current.style.transition=``)},onDragEnd:()=>{let e=D(v.current),t=A();v.current=[],O.current=null,i(!1);let n=S({x:d.current.x+E(e.x),y:d.current.y+E(e.y)},t);o(!0),j({corner:n,translation:t[n]})}});return{corner:e,isDragging:n,cornerStyle:C(e),containerRef:u,onPointerDown:M,preventClick:a,isInitialized:s}}var k=1e4;function A(){let e=s(),t=(0,p.useRef)(0),[,n]=(0,p.useReducer)(e=>e+1,0);return(0,p.useEffect)(()=>{t.current=Date.now();let r=new AbortController;return window.addEventListener(`focus`,async()=>{let i=e.__internal_environment;if(i){if(i.authConfig.claimedAt!==null)return r.abort();if(!(Date.now()<t.current+k||document.visibilityState!==`visible`))for(let e=0;e<2;e++){let{authConfig:{claimedAt:e}}=await i.fetch();if(t.current=Date.now(),e!==null){n();break}}}},{signal:r.signal}),()=>{r.abort()}},[]),a()}function j(e){try{return e()}catch{return`https://dashboard.clerk.com/~`}}var M=`18rem`,N=`220ms`,P=`180ms`,F=`cubic-bezier(0.2, 0, 0, 1)`,I=d`
  margin: 0;
  padding: 0;
  box-sizing: border-box;
  background: none;
  border: none;
  font-family:
    -apple-system,
    BlinkMacSystemFont,
    avenir next,
    avenir,
    segoe ui,
    helvetica neue,
    helvetica,
    Cantarell,
    Ubuntu,
    roboto,
    noto,
    arial,
    sans-serif;
  font-size: 1rem;
  font-weight: 400;
  line-height: 1.5;
  text-decoration: none;
  color: inherit;
  appearance: none;
`;function L(e){return e?N:P}var R=d`
  ${I};
  margin: 0.75rem 0 0;
  box-sizing: border-box;
  display: flex;
  align-items: center;
  justify-content: center;
  width: 100%;
  height: 1.75rem;
  padding: 0.25rem 0.625rem;
  border-radius: 0.375rem;
  font-size: 0.75rem;
  font-weight: 500;
  letter-spacing: 0.12px;
  color: #fde047;
  text-shadow: 0px 1px 2px rgba(0, 0, 0, 0.32);
  white-space: nowrap;
  user-select: none;
  cursor: pointer;
  background: linear-gradient(180deg, rgba(0, 0, 0, 0) 30.5%, rgba(0, 0, 0, 0.05) 100%), #454545;
  box-shadow:
    0px 0px 0px 1px rgba(255, 255, 255, 0.04) inset,
    0px 1px 0px 0px rgba(255, 255, 255, 0.04) inset,
    0px 0px 0px 1px rgba(0, 0, 0, 0.12),
    0px 1.5px 2px 0px rgba(0, 0, 0, 0.48),
    0px 0px 4px 0px rgba(243, 107, 22, 0) inset;
  outline: none;
  &:hover {
    background: #4b4b4b;
    transition: background-color 120ms ease-in-out;

    @media (prefers-reduced-motion: reduce) {
      transition: none;
    }
  }
  &:focus-visible {
    outline: 2px solid #6c47ff;
    outline-offset: 2px;
  }
`,z={idle:{triggerWidth:`14.25rem`,title:`Configure your application`,description:l(u,{children:[c(`p`,{children:`Temporary API keys are enabled so you can get started immediately.`}),c(`ul`,{children:[`Add SSO connections (eg. GitHub)`,`Set up B2B authentication`,`Enable MFA`].map(e=>c(`li`,{children:e},e))}),c(`p`,{children:`Access the dashboard to customize auth settings and explore Clerk features.`})]}),cta:{kind:`link`,text:`Configure your application`,href:({claimUrl:e})=>e}},userCreated:{triggerWidth:`15.75rem`,title:`You've created your first user!`,description:c(`p`,{children:`Head to the dashboard to customize authentication settings, view user info, and explore more features.`}),cta:{kind:`link`,text:`Configure your application`,href:({claimUrl:e})=>e}},claimed:{triggerWidth:`14.25rem`,title:`Missing environment keys`,description:c(`p`,{children:`You claimed this application but haven't set keys in your environment. Get them from the Clerk Dashboard.`}),cta:{kind:`link`,text:`Get API keys`,href:({claimUrl:e})=>e}},completed:{triggerWidth:`10.5rem`,title:`Your app is ready`,description:({appName:e,instanceUrl:t})=>l(`p`,{children:[`Your application`,` `,c(`a`,{href:t,target:`_blank`,rel:`noopener noreferrer`,children:e}),` `,`has been configured. You may now customize your settings in the Clerk dashboard.`]}),cta:{kind:`action`,text:`Dismiss`,onClick:e=>{e?.().then(()=>{window.location.reload()})}}}};function B(e,t,n){return t?`completed`:e?`claimed`:n?`userCreated`:`idle`}function V(e,t){let n=z[e],r=typeof n.description==`function`?n.description({appName:t.appName,instanceUrl:t.instanceUrl}):n.description,i=n.cta,a=i.kind===`link`?{kind:`link`,text:i.text,href:typeof i.href==`function`?i.href({claimUrl:t.claimUrl,instanceUrl:t.instanceUrl}):i.href}:{kind:`action`,text:i.text,onClick:()=>i.onClick(t.onDismiss)};return{state:e,triggerWidth:n.triggerWidth,title:n.title,description:r,cta:a}}function H(e){let t=(0,p.useId)(),r=A(),{isDragging:i,cornerStyle:a,containerRef:s,onPointerDown:u,preventClick:m,isInitialized:h}=O(),g=!!r.authConfig.claimedAt,_=typeof e.onDismiss==`function`&&g,{isSignedIn:v}=o(),y=r.displayConfig.applicationName,b=(0,p.useMemo)(()=>{if(g)return e.copyKeysUrl;let t=new URL(e.claimUrl);return t.searchParams.append(`return_url`,window.location.href),t.href},[g,e.copyKeysUrl,e.claimUrl]),x=(0,p.useMemo)(()=>j(()=>{let t=n(e.copyKeysUrl);return new URL(`${t.baseDomain}/apps/${t.appId}/instances/${t.instanceId}/user-authentication/email-phone-username`).href}),[e.copyKeysUrl]),[S,C]=(0,p.useState)(!0),w=B(g,_,!!v),T=(0,p.useMemo)(()=>V(w,{appName:y,instanceUrl:x,claimUrl:b,onDismiss:e.onDismiss}),[w,y,x,b,e.onDismiss]),E=T.cta.kind===`link`?c(`a`,{href:T.cta.href,target:`_blank`,rel:`noopener noreferrer`,css:R,children:T.cta.text}):c(`button`,{type:`button`,onClick:T.cta.onClick,css:R,children:T.cta.text});return l(`div`,{ref:s,onPointerDown:S?void 0:u,style:{...a,opacity:h?void 0:0},"data-expanded":S,css:d`
        ${I};
        position: fixed;
        z-index: 2147483647;
        border-radius: ${S?`0.75rem`:`2.5rem`};
        background-color: #1f1f1f;
        box-shadow:
          0px 0px 0px 0.5px #2f3037 inset,
          0px 1px 0px 0px rgba(255, 255, 255, 0.08) inset,
          0px 0px 0.8px 0.8px rgba(255, 255, 255, 0.2) inset,
          0px 0px 0px 0px rgba(255, 255, 255, 0.72),
          0px 16px 36px -6px rgba(0, 0, 0, 0.36),
          0px 6px 16px -2px rgba(0, 0, 0, 0.2);
        height: auto;
        isolation: isolate;
        transform: translateZ(0);
        backface-visibility: hidden;
        width: ${S?M:T.triggerWidth};
        cursor: ${i?`grabbing`:S?`default`:`grab`};
        touch-action: none;
        transition: ${i?`none`:h?`width ${L(S)} ${F}, border-radius ${L(S)} cubic-bezier(0.2, 0, 0, 1)`:`none`};

        @media (prefers-reduced-motion: reduce) {
          transition: none;
        }
        &:has(button:focus-visible) {
          outline: 2px solid #6c47ff;
          outline-offset: 2px;
        }
        &::before {
          content: '';
          pointer-events: none;
          position: absolute;
          inset: 0;
          border-radius: inherit;
          background-image: linear-gradient(180deg, rgba(255, 255, 255, 1) 0%, rgba(255, 255, 255, 0) 100%);
          opacity: 0.16;
          transition: opacity ${L(S)} ${F};

          @media (prefers-reduced-motion: reduce) {
            transition: none;
          }
        }
        &[data-expanded='true']::before,
        &:hover::before {
          opacity: 0.2;
        }
      `,children:[l(`button`,{type:`button`,"aria-label":`Keyless prompt`,"aria-controls":t,"aria-expanded":S,onClick:()=>{m||C(e=>!e)},css:d`
          ${I};
          display: flex;
          align-items: center;
          width: 100%;
          border-radius: inherit;
          padding-inline: 0.75rem;
          gap: 0.25rem;
          height: 2.5rem;
          outline: none;
          cursor: pointer;
          user-select: none;
        `,children:[l(`svg`,{css:d`
            width: 1rem;
            height: 1rem;
            flex-shrink: 0;
          `,fill:`none`,viewBox:`0 0 128 128`,children:[c(`circle`,{cx:`64`,cy:`64`,r:`20`,fill:`#fff`}),c(`path`,{fill:`#fff`,fillOpacity:`.4`,d:`M99.572 10.788c1.999 1.34 2.17 4.156.468 5.858L85.424 31.262c-1.32 1.32-3.37 1.53-5.033.678A35.846 35.846 0 0 0 64 28c-19.882 0-36 16.118-36 36a35.846 35.846 0 0 0 3.94 16.391c.851 1.663.643 3.712-.678 5.033L16.646 100.04c-1.702 1.702-4.519 1.531-5.858-.468C3.974 89.399 0 77.163 0 64 0 28.654 28.654 0 64 0c13.163 0 25.399 3.974 35.572 10.788Z`}),c(`path`,{fill:`#fff`,d:`M100.04 111.354c1.702 1.702 1.531 4.519-.468 5.858C89.399 124.026 77.164 128 64 128c-13.164 0-25.399-3.974-35.572-10.788-2-1.339-2.17-4.156-.468-5.858l14.615-14.616c1.322-1.32 3.37-1.53 5.033-.678A35.847 35.847 0 0 0 64 100a35.846 35.846 0 0 0 16.392-3.94c1.662-.852 3.712-.643 5.032.678l14.616 14.616Z`})]}),c(`span`,{css:d`
            ${I};
            font-size: 0.875rem;
            font-weight: 500;
            color: #d9d9d9;
            white-space: nowrap;
          `,children:T.title}),c(`svg`,{css:d`
            width: 1rem;
            height: 1rem;
            flex-shrink: 0;
            color: #d9d9d9;
            margin-inline-start: auto;
            opacity: ${S?.5:0};
            transition: opacity ${L(S)} ease-out;

            @media (prefers-reduced-motion: reduce) {
              transition: none;
            }
            ${S&&d`
              button:hover & {
                opacity: 1;
              }
            `}
          `,viewBox:`0 0 16 16`,fill:`none`,"aria-hidden":`true`,xmlns:`http://www.w3.org/2000/svg`,children:c(`path`,{d:`M3.75 8H12.25`,stroke:`currentColor`,strokeWidth:`1.5`,strokeLinecap:`round`,strokeLinejoin:`round`})})]}),c(`div`,{id:t,...f(!S),css:d`
          ${I};
          display: grid;
          grid-template-rows: ${S?`1fr`:`0fr`};
          transition: grid-template-rows ${L(S)} ${F};

          @media (prefers-reduced-motion: reduce) {
            transition: none;
          }
        `,children:c(`div`,{css:d`
            ${I};
            min-height: 0;
            overflow: hidden;
          `,children:l(`div`,{css:d`
              ${I};
              width: ${M};
              padding-inline: 0.75rem;
              padding-block-end: 0.75rem;
              opacity: ${+!!S};
              transition: opacity ${L(S)} ${F};

              @media (prefers-reduced-motion: reduce) {
                transition: none;
              }
            `,children:[c(`div`,{css:d`
                ${I};
                display: flex;
                flex-direction: column;
                gap: 0.5rem;
                & ul {
                  ${I};
                  list-style: disc;
                  padding-left: 1rem;
                }
                & p,
                & li {
                  ${I};
                  color: #b4b4b4;
                  font-size: 0.8125rem;
                  font-weight: 400;
                  line-height: 1rem;
                  text-wrap: pretty;
                }
                & a {
                  color: #fde047;
                  font-weight: 500;
                  outline: none;
                  text-decoration: underline;
                  &:focus-visible {
                    outline: 2px solid #6c47ff;
                    outline-offset: 2px;
                  }
                }
              `,children:T.description}),E]})})})]})}function U(e){return c(t,{children:c(H,{...e})})}export{U as KeylessPrompt,B as getCurrentState,V as getResolvedContent};