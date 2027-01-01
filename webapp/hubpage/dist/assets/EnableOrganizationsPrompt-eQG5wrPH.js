import{r as e}from"./rolldown-runtime-XKyaHtl9.js";import{a as t,n}from"./EnvironmentContext-oWrcJDtD.js";import{t as r}from"./InternalThemeProvider-BZOpT41z.js";import{Q as i,d as a}from"./customizables-BjUFf54x.js";import{t as o}from"./Modal-XfigmH_F.js";import{t as s}from"./Portal-BibPt1sa.js";import{i as c,n as l,r as u,t as d}from"./shared-DLVu5MHD.js";import{i as f}from"./react-runtime-C1iE8mnY.js";import{f as p,l as m}from"./react-rKUawa0G.js";import{n as h,r as g,t as _}from"./emotion-react-jsx-runtime.browser.esm-DLkkFApK.js";var v=e(f(),1),y=`https://dashboard.clerk.com/~/organizations-settings`,b=({caller:e,onSuccess:r,onClose:u})=>{let d=p(),[f,m]=(0,v.useState)(!1),[b,x]=(0,v.useState)(!1),[w,D]=(0,v.useState)(null),[O,A]=(0,v.useState)(!1),j=(0,v.useRef)(null),F=n(),I=(0,v.useId)(),L=t(),R=L.__internal_keyless_claimKeylessApplicationUrl,z=L.__internal_keyless_copyInstanceKeysUrl,B=!!R&&!!z,V=F.authConfig.claimedAt!==null,H=b&&B&&!V,U=!e.startsWith(`use`),W=F?.organizationSettings.forceOrganizationSelection!==void 0;return h(s,{children:h(o,{canCloseModal:!1,containerSx:()=>({alignItems:`center`}),initialFocusRef:j,children:g(l,{sx:()=>({display:`flex`,flexDirection:`column`,width:`30rem`,maxWidth:`calc(100vw - 2rem)`}),children:[g(a,{direction:`col`,sx:e=>({padding:`${e.sizes.$4} ${e.sizes.$6}`,paddingBottom:e.sizes.$4,gap:e.sizes.$2}),children:[g(a,{as:`header`,align:`center`,sx:e=>({gap:e.sizes.$2}),children:[h(P,{isEnabled:b}),h(`h1`,{css:[c,i`
                    color: white;
                    font-size: 0.875rem;
                    font-weight: 500;
                    outline: none;
                  `],tabIndex:-1,ref:j,children:b?`Organizations feature enabled`:`Organizations feature required`})]}),h(a,{direction:`col`,align:`start`,sx:e=>({gap:e.sizes.$0x5}),children:b?g(`p`,{css:[c,i`
                      color: #b4b4b4;
                      font-size: 0.8125rem;
                      font-weight: 400;
                      line-height: 1.3;
                    `],children:[H?w?`Organizations are now enabled and a default organization named "${w}" was created. Claim your application to save this configuration and access the full dashboard.`:`Organizations are now enabled! Claim your application to save this configuration and access the full dashboard.`:d.user&&w?`The Organizations feature has been enabled for your application. A default organization named "${w}" was created automatically. You can manage or rename it in your`:`The Organizations feature has been enabled for your application. You can manage it in your`,!H&&g(_,{children:[` `,h(N,{href:y,target:`_blank`,rel:`noopener noreferrer`,children:`dashboard`}),`.`]})]}):g(_,{children:[g(`p`,{id:I,css:[c,i`
                        color: #b4b4b4;
                        font-size: 0.8125rem;
                        font-weight: 400;
                        line-height: 1.23;
                      `],children:[`Enable Organizations to use`,` `,h(`code`,{css:[c,i`
                          font-size: 0.75rem;
                          color: white;
                          font-family: monospace;
                          line-height: 1.23;
                        `],children:U?`<${e} />`:e}),` `]}),h(N,{href:`https://clerk.com/docs/guides/organizations/overview`,target:`_blank`,rel:`noopener noreferrer`,children:`Learn more`})]})}),W&&!b&&h(a,{sx:e=>({marginTop:e.sizes.$2}),direction:`col`,children:g(k,{value:O?`optional`:`required`,onChange:e=>A(e===`optional`),labelledBy:I,children:[h(M,{value:`required`,label:g(a,{wrap:`wrap`,sx:e=>({columnGap:e.sizes.$2,rowGap:e.sizes.$1}),children:[h(`span`,{children:`Membership required`}),h(E,{children:`Standard`})]}),description:g(_,{children:[h(`span`,{className:`block`,children:`Users need to belong to at least one organization.`}),h(`span`,{children:`Common for most B2B SaaS applications`})]})}),h(M,{value:`optional`,label:`Membership optional`,description:`Users can work outside of an organization with a personal account`})]})})]}),h(`span`,{css:i`
              height: 1px;
              display: block;
              width: calc(100% - 2px);
              margin-inline: auto;
              background-color: #151515;
              box-shadow: 0px 1px 0px 0px #424242;
            `}),h(a,{justify:`center`,sx:e=>({padding:`${e.sizes.$4} ${e.sizes.$6}`,gap:e.sizes.$3,justifyContent:`flex-end`}),children:b?H?g(_,{children:[h(T,{variant:`outline`,onClick:()=>{r?.()},children:d.user?`Continue`:`I’ll do it later`}),h(N,{href:R,target:`_blank`,rel:`noopener noreferrer`,onClick:e=>{if(R){let t=new URL(R);t.searchParams.append(`return_url`,window.location.href),e.currentTarget.href=t.href}d.__internal_closeEnableOrganizationsPrompt?.()},css:i`
                      ${S}
                      ${C}
                      color: #fde047;
                      text-decoration: none;
                    `,children:`Claim your application`})]}):h(T,{variant:`solid`,onClick:()=>{d.user?r?.():(d.redirectToSignIn(),d.__internal_closeEnableOrganizationsPrompt?.())},children:d.user?`Continue`:`Sign in to continue`}):g(_,{children:[h(T,{variant:`outline`,onClick:()=>{d?.__internal_closeEnableOrganizationsPrompt?.(),u?.()},children:`I'll remove it myself`}),h(T,{variant:`solid`,onClick:()=>{m(!0);let e={enable_organizations:!0};W&&(e.organization_allow_personal_accounts=O),F.__internal_enableEnvironmentSetting(e).then(async()=>{D((await d.user?.getOrganizationMemberships())?.data[0]?.organization.name??null),x(!0),m(!1)}).catch(()=>{m(!1)})},disabled:f,children:`Enable Organizations`})]})})]})})})},x=e=>h(r,{children:h(b,{...e})}),S=i`
  ${c};
  cursor: pointer;
  display: flex;
  align-items: center;
  justify-content: center;
  height: 1.75rem;
  padding: 0.375rem 0.625rem;
  border-radius: 0.375rem;
  font-size: 0.75rem;
  font-weight: 500;
  letter-spacing: 0.12px;
  color: white;
  text-shadow: 0px 1px 2px rgba(0, 0, 0, 0.32);
  white-space: nowrap;
  user-select: none;
  color: white;
  outline: none;

  &:not(:disabled) {
    transition: 120ms ease-in-out;
    transition-property: background-color, border-color, box-shadow, color;
  }

  &:disabled {
    opacity: 0.6;
    cursor: not-allowed;
  }

  &:focus-visible:not(:disabled) {
    outline: 2px solid white;
    outline-offset: 2px;
  }
`,C=i`
  background: linear-gradient(180deg, rgba(0, 0, 0, 0) 30.5%, rgba(0, 0, 0, 0.05) 100%), #454545;
  box-shadow:
    0 0 3px 0 rgba(253, 224, 71, 0) inset,
    0 0 0 1px rgba(255, 255, 255, 0.04) inset,
    0 1px 0 0 rgba(255, 255, 255, 0.04) inset,
    0 0 0 1px rgba(0, 0, 0, 0.12),
    0 1.5px 2px 0 rgba(0, 0, 0, 0.48);

  &:hover:not(:disabled) {
    background: linear-gradient(180deg, rgba(0, 0, 0, 0) 30.5%, rgba(0, 0, 0, 0.15) 100%), #5f5f5f;
    box-shadow:
      0 0 3px 0 rgba(253, 224, 71, 0) inset,
      0 0 0 1px rgba(255, 255, 255, 0.04) inset,
      0 1px 0 0 rgba(255, 255, 255, 0.04) inset,
      0 0 0 1px rgba(0, 0, 0, 0.12),
      0 1.5px 2px 0 rgba(0, 0, 0, 0.48);
  }
`,w={solid:C,outline:i`
  border: 1px solid rgba(118, 118, 132, 0.25);
  background: rgba(69, 69, 69, 0.1);

  &:hover:not(:disabled) {
    border-color: rgba(118, 118, 132, 0.5);
  }
`},T=(0,v.forwardRef)(({variant:e=`solid`,...t},n)=>h(`button`,{ref:n,type:`button`,css:[S,w[e]],...t})),E=({children:e})=>h(`span`,{css:i`
        ${c};
        display: inline-flex;
        align-items: center;
        padding: 0.125rem 0.375rem;
        border-radius: 0.25rem;
        font-size: 0.6875rem;
        font-weight: 500;
        line-height: 1.23;
        background-color: #ebebeb;
        color: #2b2b34;
        white-space: nowrap;
      `,children:e}),[D,O]=m(`RadioGroupContext`),k=({value:e,onChange:t,children:n,labelledBy:r})=>{let i=(0,v.useId)(),o=v.useMemo(()=>({value:{name:i,value:e,onChange:t}}),[i,e,t]);return h(D.Provider,{value:o,children:h(a,{role:`radiogroup`,direction:`col`,gap:3,"aria-orientation":`vertical`,"aria-labelledby":r,children:n})})},A=`1rem`,j=`0.5rem`,M=({value:e,label:t,description:n})=>{let{name:r,value:o,onChange:s}=O(),l=(0,v.useId)(),u=e===o;return g(a,{direction:`col`,gap:1,children:[g(`label`,{css:i`
          ${c};
          display: flex;
          align-items: flex-start;
          gap: ${j};
          cursor: pointer;
          user-select: none;

          &:has(input:focus-visible) > span:first-of-type {
            outline: 2px solid white;
            outline-offset: 2px;
          }

          &:hover:has(input:not(:checked)) > span:first-of-type {
            background-color: rgba(255, 255, 255, 0.08);
          }

          &:hover:has(input:checked) > span:first-of-type {
            background-color: rgba(108, 71, 255, 0.8);
            background-color: color-mix(in srgb, #6c47ff 80%, transparent);
          }
        `,children:[h(`input`,{type:`radio`,name:r,value:e,checked:u,onChange:()=>s(e),"aria-describedby":n?l:void 0,css:i`
            ${c};
            position: absolute;
            width: 1px;
            height: 1px;
            padding: 0;
            margin: -1px;
            overflow: hidden;
            clip: rect(0, 0, 0, 0);
            white-space: nowrap;
            border-width: 0;
          `}),h(`span`,{"aria-hidden":`true`,css:i`
            ${c};
            position: relative;
            display: inline-flex;
            align-items: center;
            justify-content: center;
            width: ${A};
            height: ${A};
            margin-top: 0.125rem;
            flex-shrink: 0;
            border-radius: 50%;
            border: 1px solid rgba(255, 255, 255, 0.3);
            background-color: transparent;
            transition: 120ms ease-in-out;
            transition-property: border-color, background-color, box-shadow;

            ${u&&i`
              border-width: 2px;
              border-color: #6c47ff;
              background-color: #6c47ff;
              background-color: color-mix(in srgb, #6c47ff 100%, transparent);
              box-shadow: 0 0 0 2px rgba(108, 71, 255, 0.2);
            `}

            &::after {
              content: '';
              position: absolute;
              width: 0.375rem;
              height: 0.375rem;
              border-radius: 50%;
              background-color: white;
              opacity: ${+!!u};
              transform: scale(${+!!u});
              transition: 120ms ease-in-out;
              transition-property: opacity, transform;
            }
          `}),h(`span`,{css:[c,i`
              font-size: 0.875rem;
              font-weight: 500;
              line-height: 1.25;
              color: white;
            `],children:t})]}),n&&h(`span`,{id:l,css:[c,i`
              padding-inline-start: calc(${A} + ${j});
              font-size: 0.75rem;
              line-height: 1.33;
              color: #c3c3c6;
              text-wrap: pretty;
            `],children:n})]})},N=(0,v.forwardRef)(({children:e,css:t,...n},r)=>h(`a`,{ref:r,...n,css:[c,i`
            color: #a8a8ff;
            font-size: inherit;
            font-weight: 500;
            line-height: 1.3;
            font-size: 0.8125rem;
            min-width: 0;
          `,t],children:e})),P=({isEnabled:e})=>{let[t,n]=(0,v.useState)(0);(0,v.useLayoutEffect)(()=>{if(e){n(e=>e===0?180:0);return}let t=setInterval(()=>{n(e=>e===0?180:0)},2e3);return()=>clearInterval(t)},[e]);let r=`idle`,a=`warning`;e&&(t===0?(r=`success`,a=`warning`):(a=`success`,r=`idle`));let o=e=>{switch(e){case`idle`:return h(d,{});case`success`:return h(u,{css:i`
              width: 1.25rem;
              height: 1.25rem;
            `});case`warning`:return g(`svg`,{css:i`
              width: 1.25rem;
              height: 1.25rem;
            `,viewBox:`0 0 20 20`,fill:`none`,xmlns:`http://www.w3.org/2000/svg`,children:[h(`path`,{opacity:`0.2`,d:`M17.25 10C17.25 14.0041 14.0041 17.25 10 17.25C5.99594 17.25 2.75 14.0041 2.75 10C2.75 5.99594 5.99594 2.75 10 2.75C14.0041 2.75 17.25 5.99594 17.25 10Z`,fill:`#EAB308`}),h(`path`,{fillRule:`evenodd`,clipRule:`evenodd`,d:`M10 3.5C6.41015 3.5 3.5 6.41015 3.5 10C3.5 13.5899 6.41015 16.5 10 16.5C13.5899 16.5 16.5 13.5899 16.5 10C16.5 6.41015 13.5899 3.5 10 3.5ZM2 10C2 5.58172 5.58172 2 10 2C14.4183 2 18 5.58172 18 10C18 14.4183 14.4183 18 10 18C5.58172 18 2 14.4183 2 10Z`,fill:`#EAB308`}),h(`path`,{fillRule:`evenodd`,clipRule:`evenodd`,d:`M10 6C10.5523 6 11 6.44772 11 7V9C11 9.55228 10.5523 10 10 10C9.44772 10 9 9.55228 9 9V7C9 6.44772 9.44772 6 10 6Z`,fill:`#EAB308`}),h(`path`,{fillRule:`evenodd`,clipRule:`evenodd`,d:`M10 12C10.5523 12 11 12.4477 11 13V13.01C11 13.5623 10.5523 14.01 10 14.01C9.44772 14.01 9 13.5623 9 13.01V13C9 12.4477 9.44772 12 10 12Z`,fill:`#EAB308`})]})}};return h(`div`,{css:i`
        perspective: 1000px;
        width: 1.25rem;
        height: 1.25rem;
      `,children:g(`div`,{css:i`
          position: relative;
          width: 100%;
          height: 100%;
          transform-style: preserve-3d;
          transition: transform 0.6s ease-in-out;
          transform: rotateY(${t}deg);

          @media (prefers-reduced-motion: reduce) {
            transition: none;
          }
        `,children:[h(`span`,{"aria-hidden":!0,css:i`
            position: absolute;
            width: 100%;
            height: 100%;
            backface-visibility: hidden;
            display: flex;
            align-items: center;
            justify-content: center;
            -webkit-font-smoothing: antialiased;
            transform: rotateY(0deg);
          `,children:o(r)}),h(`span`,{"aria-hidden":!0,css:i`
            position: absolute;
            width: 100%;
            height: 100%;
            backface-visibility: hidden;
            transform: rotateY(180deg);
            display: flex;
            align-items: center;
            justify-content: center;
            -webkit-font-smoothing: antialiased;
          `,children:o(a)})]})})};export{x as EnableOrganizationsPrompt};