FROM busybox
COPY stamp /stamp
RUN sleep 1 && echo step1 >> /steps
RUN sleep 1 && echo step2 >> /steps
RUN sleep 1 && echo step3 >> /steps
RUN sleep 1 && echo step4 >> /steps
RUN sleep 1 && echo step5 >> /steps
RUN sleep 1 && echo step6 >> /steps
RUN sleep 1 && echo step7 >> /steps
RUN sleep 1 && echo step8 >> /steps
RUN sleep 1 && echo step9 >> /steps
RUN sleep 1 && echo step10 >> /steps
RUN sleep 1 && echo step11 >> /steps
CMD ["sh","-c","echo web ready; while :; do date; sleep 5; done"]
