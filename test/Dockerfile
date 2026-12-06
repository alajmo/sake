FROM ubuntu:latest

RUN apt-get update && apt-get install openssh-server vim sudo -y

RUN useradd --user-group --system --create-home -s /bin/bash --no-log-init test

RUN echo 'test:test' | chpasswd

USER test

RUN mkdir /home/test/.ssh && touch /home/test/.ssh

COPY --chown=test:test ./authorized_keys /home/test/.ssh/authorized_keys

USER root

# A user that sudo asks for a password
RUN useradd --user-group --system --create-home -s /bin/bash --no-log-init pwuser
RUN echo 'pwuser:pw-secret' | chpasswd

USER pwuser

RUN mkdir /home/pwuser/.ssh

COPY --chown=pwuser:pwuser ./authorized_keys /home/pwuser/.ssh/authorized_keys

USER root

RUN usermod -aG sudo test
RUN echo 'pwuser ALL=(ALL) ALL' > /etc/sudoers.d/pwuser && chmod 440 /etc/sudoers.d/pwuser
RUN echo '%sudo ALL=(ALL) NOPASSWD:ALL' >> /etc/sudoers
RUN echo 'MaxStartups 100:30:100' >> /etc/ssh/sshd_config

RUN service ssh start

WORKDIR /home/test

ENTRYPOINT [ "/usr/sbin/sshd", "-D" ]
